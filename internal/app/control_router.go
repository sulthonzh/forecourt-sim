// SPDX-License-Identifier: Apache-2.0
package app

import (
	"encoding/json"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/control"
	"github.com/sulthonzh/forecourt-sim/internal/core"
	"github.com/sulthonzh/forecourt-sim/internal/version"
)

// msDuration converts milliseconds to a duration.
func msDuration(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

// parseDetailRunes caps the json parse detail appended to a
// malformed-body message: the integrator sees which byte failed, the
// message stays bounded no matter what the decoder reports.
const parseDetailRunes = 120

// clipRunes bounds s to its first max runes.
func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// ControlRouter builds the control plane HTTP router over this
// station, recording request and response pairs when recording runs
// and counting every answered request, with the inflight gauge
// bracketing the endpoint logic. The /metrics scrape and rate
// limited rejections never reach the wrappers, so they write no
// transcript record.
func (s *Station) ControlRouter() *control.Router {
	get := func(path, rid string) (int, any) { return s.controlGet(path) }
	post := func(path string, body []byte, rid string) (int, any) { return s.controlPost(path, body) }
	if s.rec != nil {
		get = func(path, rid string) (int, any) {
			pre := s.now()
			status, out := s.controlGet(path)
			s.rec.controlPairAt(pre, "GET", path, rid, nil, status, out)
			return status, out
		}
		post = func(path string, body []byte, rid string) (int, any) {
			pre := s.now()
			status, out := s.controlPost(path, body)
			s.rec.controlPairAt(pre, "POST", path, rid, body, status, out)
			return status, out
		}
	}
	getInflight := func(path, rid string) (int, any) {
		s.m.inflightEnter()
		defer s.m.inflightLeave()
		return get(path, rid)
	}
	postInflight := func(path string, body []byte, rid string) (int, any) {
		s.m.inflightEnter()
		defer s.m.inflightLeave()
		return post(path, body, rid)
	}
	return &control.Router{
		Get:     getInflight,
		Post:    postInflight,
		Limit:   s.limiter,
		Metrics: s.metricsText,
		Observe: func(endpoint, method string, status int) {
			s.m.controlReq(endpoint, method, status)
		},
	}
}

func (s *Station) errBody(err error) (int, any) {
	if ce, ok := err.(*core.Error); ok {
		code := control.StatusBadRequest
		if ce.Code == contract.CodeNotFound {
			code = control.StatusNotFound
		}
		return code, control.ErrorBody(ce.Code, ce.Message)
	}
	return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, err.Error())
}

func (s *Station) controlGet(path string) (int, any) {
	switch path {
	case "/healthz":
		return control.StatusOK, map[string]any{"ok": true, "version": version.Value}
	case "/station":
		return control.StatusOK, s.doc
	case "/clock":
		return control.StatusOK, s.clockState()
	case "/devices":
		return control.StatusOK, s.devices()
	case "/faults":
		return control.StatusOK, map[string]any{"faults": s.Faults()}
	case "/scenarios":
		return control.StatusOK, map[string]any{"scenarios": []string{"golden"}}
	case "/snapshots":
		return control.StatusOK, map[string]any{"snapshots": s.Snapshots()}
	case "/oracle":
		return control.StatusOK, s.OracleReport()
	case "/recordings":
		return control.StatusOK, map[string]any{"recording": s.recPath != "", "path": s.recPath}
	case "/":
		return control.StatusOK, map[string]any{
			"endpoints": []string{
				"/healthz", "/station", "/clock", "/devices", "/actions",
				"/faults", "/scenarios", "/snapshots", "/reset", "/oracle",
				"/recordings",
			},
		}
	default:
		return control.StatusNotFound, control.ErrorBody(contract.CodeNotFound, "no such endpoint "+path)
	}
}

func (s *Station) controlPost(path string, body []byte) (int, any) {
	switch path {
	case "/clock":
		var in contract.ClockInput
		if err := json.Unmarshal(body, &in); err != nil {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "malformed clock input: "+clipRunes(err.Error(), parseDetailRunes))
		}
		if in.AdvanceMS != nil {
			if s.o.ClockMode != "manual" {
				return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "advance_ms is only for the manual clock; the real clock follows wall time and only accepts speed changes")
			}
			if err := s.clk.Advance(msDuration(*in.AdvanceMS)); err != nil {
				return s.errBody(err)
			}
		}
		if in.Speed != nil {
			if *in.Speed < 0.1 || *in.Speed > 100 {
				return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "speed must be 0.1 to 100")
			}
			s.setSpeed(*in.Speed)
		}
		return control.StatusOK, s.clockState()
	case "/actions":
		var a contract.Action
		if err := json.Unmarshal(body, &a); err != nil {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "malformed action: "+clipRunes(err.Error(), parseDetailRunes))
		}
		if deviceMessage(a.Type) {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "device messages are not control actions")
		}
		if err := s.ApplyAction(a); err != nil {
			return s.errBody(err)
		}
		return control.StatusOK, map[string]any{"accepted": true}
	case "/faults":
		var f contract.Fault
		if err := json.Unmarshal(body, &f); err != nil {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "malformed fault: "+clipRunes(err.Error(), parseDetailRunes))
		}
		if err := s.SetFault(f.Type, f.On); err != nil {
			return s.errBody(err)
		}
		return control.StatusOK, map[string]any{"faults": s.Faults()}
	case "/scenarios":
		var in struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "scenarios need a name: "+clipRunes(err.Error(), parseDetailRunes))
		}
		if in.Name == "" {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "scenarios need a name")
		}
		if err := s.StartScenario(in.Name); err != nil {
			return s.errBody(err)
		}
		return control.StatusOK, map[string]any{"started": in.Name}
	case "/snapshots":
		var in struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			// the discarded-decoder residual: a malformed snapshots
			// body answers bad_request like the other decoders
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "malformed snapshot input: "+clipRunes(err.Error(), parseDetailRunes))
		}
		snap := s.Snapshot(in.Name)
		return control.StatusOK, snap
	case "/reset":
		var in contract.ResetInput
		if err := json.Unmarshal(body, &in); err != nil {
			return control.StatusBadRequest, control.ErrorBody(contract.CodeBadRequest, "malformed reset input: "+clipRunes(err.Error(), parseDetailRunes))
		}
		var err error
		if in.SnapshotID == "" {
			err = s.ResetInitial()
		} else {
			err = s.Restore(in.SnapshotID)
		}
		if err != nil {
			return s.errBody(err)
		}
		return control.StatusOK, map[string]any{"restored": true, "clock_nanos": s.clk.Nanos()}
	default:
		return control.StatusNotFound, control.ErrorBody(contract.CodeNotFound, "no such endpoint "+path)
	}
}

func (s *Station) clockState() contract.ClockState {
	return contract.ClockState{
		Now:   s.now(),
		Nanos: s.clk.Nanos(),
		Mode:  s.o.ClockMode,
		Speed: s.speedValue(),
		Seed:  s.o.Seed,
	}
}

// devices reports the device states and the tank stock.
func (s *Station) devices() map[string]any {
	fps := []contract.FpStatus{}
	for _, m := range s.fps {
		fps = append(fps, m.Status())
	}
	tanks := []map[string]any{}
	for _, t := range s.doc.Tanks {
		tanks = append(tanks, map[string]any{
			"id":          t.ID,
			"product_id":  t.ProductID,
			"stock_ml":    s.core.Stock(t.ID),
			"capacity_ml": s.core.Capacity(t.ID),
		})
	}
	out := map[string]any{
		"fuelling_points": fps,
		"tanks":           tanks,
		"payment":         s.term.Export(),
		"printer":         s.printer.Status(),
	}
	disp := []contract.DispenserStatus{}
	for _, d := range s.sortedDispensers() {
		disp = append(disp, d.GetStatus())
	}
	out["dispensers"] = disp
	return out
}
