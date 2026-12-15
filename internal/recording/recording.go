// SPDX-License-Identifier: Apache-2.0
// Package recording holds the transcript replay engine and the TCP
// recording proxy. The station writes transcripts; this package reads
// and re-runs them.
package recording

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// Report is the replay result.
type Report struct {
	Inputs     int     `json:"inputs"`
	Outputs    int     `json:"outputs"`
	Matched    int     `json:"matched"`
	Mismatched int     `json:"mismatched"`
	Details    []Error `json:"details,omitempty"`
}

// Error is one mismatched output pair.
type Error struct {
	Kind     string `json:"kind"`
	Recorded string `json:"recorded"`
	Produced string `json:"produced"`
}

// ReplayFile re-runs a transcript against a fresh station built from
// the header and compares every output by canonical JSON equality.
func ReplayFile(path string) (Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	var records []contract.TranscriptRecord
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return Report{}, fmt.Errorf("transcript line: %w", err)
		}
		records = append(records, rec)
	}
	if len(records) < 2 || records[0].Kind != "header" || records[len(records)-1].Kind != "end" {
		return Report{}, fmt.Errorf("transcript must start with a header and end with an end record")
	}
	header := records[0]
	if header.Config == nil || header.Seed == nil {
		return Report{}, fmt.Errorf("header carries no config or seed")
	}

	st, err := app.LoadWithDoc(*header.Config, app.Options{
		Seed:      *header.Seed,
		ClockMode: "manual",
		FillMode:  header.FillMode,
		Component: app.ComponentNone,
	})
	if err != nil {
		return Report{}, err
	}
	if header.Scenario != "" {
		if err := st.StartScenario(header.Scenario); err != nil {
			return Report{}, err
		}
	}
	st.ArmEngines()

	// inputs in (ts, seq) order; outputs sorted per kind (each
	// interface stamps its own sequence, so a global sort across
	// kinds is meaningless)
	var inputs, outputs []contract.TranscriptRecord
	for _, rec := range records[1 : len(records)-1] {
		switch rec.Kind {
		case "fcc_in", "disp_in", "pay_in", "printer_in", "ctl_req":
			inputs = append(inputs, rec)
		case "fcc_out", "disp_out", "pay_out", "printer_out", "ctl_res":
			outputs = append(outputs, rec)
		}
	}
	sort.SliceStable(inputs, func(i, j int) bool {
		if inputs[i].Ts != inputs[j].Ts {
			return inputs[i].Ts < inputs[j].Ts
		}
		return inputs[i].Seq < inputs[j].Seq
	})
	byKind := map[string][]contract.TranscriptRecord{}
	for _, rec := range outputs {
		byKind[rec.Kind] = append(byKind[rec.Kind], rec)
	}
	for kind := range byKind {
		list := byKind[kind]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Ts != list[j].Ts {
				return list[i].Ts < list[j].Ts
			}
			return list[i].Seq < list[j].Seq
		})
		byKind[kind] = list
	}

	rep := Report{Inputs: len(inputs), Outputs: len(outputs)}
	memories := map[int64]*server.ConnMemory{}
	produced := map[string][]contract.Envelope{}
	produce := func(kind string, env contract.Envelope) {
		produced[kind] = append(produced[kind], env)
	}
	var capMu sync.Mutex
	st.FCC().SetCapture(func(env contract.Envelope) {
		capMu.Lock()
		produce("fcc_out", env)
		_ = st.NextSeq() // the fcc_out record consumes one
		capMu.Unlock()
	})
	st.SetEngineCapture(func(surface string, env contract.Envelope) {
		capMu.Lock()
		produce(surface, env)
		_ = st.NextSeq() // the surface record consumes one
		capMu.Unlock()
	})
	canonicalEnvelope := func(env contract.Envelope) string {
		b, _ := json.Marshal(env)
		var v any
		_ = json.Unmarshal(b, &v)
		out, _ := json.Marshal(v)
		return string(out)
	}
	advanceTo := func(ts string) {
		if ts == "" {
			return
		}
		t, err := time.Parse(contract.TsLayout, ts)
		if err != nil {
			return
		}
		target := t.Sub(st.Clock().Epoch()).Nanoseconds()
		// the clock may already sit at or past the target (a control
		// action moved it); only the remaining gap is advanced
		if target > st.Clock().Nanos() {
			_ = st.Clock().Advance(time.Duration(target - st.Clock().Nanos()))
		}
	}

	for _, in := range inputs {
		advanceTo(in.Ts)
		conn := in.Conn
		mem := memories[conn]
		if mem == nil {
			mem = server.NewConnMemory()
			memories[conn] = mem
		}
		switch in.Kind {
		case "fcc_in":
			var env contract.Envelope
			if err := json.Unmarshal(in.Msg, &env); err != nil {
				return rep, fmt.Errorf("fcc_in msg: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			resp, events := st.FCC().Process(mem, env)
			if resp != nil {
				_ = st.NextSeq() // and one per fcc_out record
				produce("fcc_out", *resp)
			}
			for _, ev := range events {
				_ = st.NextSeq()
				produce("fcc_out", ev)
			}
		case "disp_in":
			var env contract.Envelope
			if err := json.Unmarshal(in.Msg, &env); err != nil {
				return rep, fmt.Errorf("disp_in msg: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			resp, events := st.Dispense(env, mem)
			if resp != nil {
				resp.Seq = st.NextSeq() // the wire stamp
				produce("disp_out", *resp)
				_ = st.NextSeq() // and the record
			}
			for _, ev := range events {
				ev.Seq = st.NextSeq()
				produce("disp_out", ev)
				_ = st.NextSeq()
			}
		case "pay_in":
			var env contract.Envelope
			if err := json.Unmarshal(in.Msg, &env); err != nil {
				return rep, fmt.Errorf("pay_in msg: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			resp, events := st.Pay(env, mem)
			if resp != nil {
				resp.Seq = st.NextSeq() // the wire stamp
				produce("pay_out", *resp)
				_ = st.NextSeq() // and the record
			}
			for _, ev := range events {
				ev.Seq = st.NextSeq()
				produce("pay_out", ev)
				_ = st.NextSeq()
			}
		case "printer_in":
			rawBytes, err := base64.StdEncoding.DecodeString(in.Raw)
			if err != nil {
				return rep, fmt.Errorf("printer_in raw: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			closed, _ := st.Printer().Write(rawBytes)
			for _, rc := range closed {
				_ = st.NextSeq() // one per printer_out record
				produce("printer_out", contract.Envelope{V: 1, Type: "printer_out", Ts: in.Ts, Data: json.RawMessage(canonicalBytes(rc))})
			}
		case "ctl_req":
			var req struct {
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body"`
			}
			if err := json.Unmarshal(in.Msg, &req); err != nil {
				return rep, fmt.Errorf("ctl_req msg: %w", err)
			}
			router := st.ControlRouter()
			var status int
			var out any
			if req.Method == "GET" {
				status, out = router.Get(req.Path, "")
			} else {
				status, out = router.Post(req.Path, []byte(req.Body), "")
			}
			_ = st.NextSeq() // the ctl_res record consumes one
			produce("ctl_res", contract.Envelope{V: 1, Type: "ctl_res", Ts: in.Ts, Data: json.RawMessage(canonicalBytes(map[string]any{"status": status, "body": out}))})
		}
	}

	// advance to the end record's ts
	if end := records[len(records)-1]; end.Ts != "" {
		advanceTo(end.Ts)
	}

	// compare pairwise within each kind by canonical JSON
	compare := func(kind string, recorded []contract.TranscriptRecord, made []contract.Envelope, contentOnly bool) {
		for i := range recorded {
			if i >= len(made) {
				rep.Mismatched++
				rep.Details = append(rep.Details, Error{Kind: kind, Recorded: canonicalOf(recorded[i]), Produced: "(missing)"})
				continue
			}
			var rec, prod string
			switch {
			case contentOnly:
				rec = canonicalOf(recorded[i])
				prod = canonicalBytes(made[i].Data)
			case kind == "disp_out" || kind == "pay_out":
				// these envelopes carry the station delivery seq,
				// which is transport bookkeeping: compare content
				rec = canonicalWithoutSeqOfRecord(recorded[i])
				prod = canonicalWithoutSeq(made[i])
			default:
				rec = canonicalOf(recorded[i])
				prod = canonicalEnvelope(made[i])
			}
			if rec == prod {
				rep.Matched++
				continue
			}
			rep.Mismatched++
			rep.Details = append(rep.Details, Error{Kind: kind, Recorded: rec, Produced: prod})
		}
		for i := len(recorded); i < len(made); i++ {
			rep.Mismatched++
		}
	}
	compare("fcc_out", byKind["fcc_out"], produced["fcc_out"], false)
	compare("disp_out", byKind["disp_out"], produced["disp_out"], false)
	compare("pay_out", byKind["pay_out"], produced["pay_out"], false)
	compare("printer_out", byKind["printer_out"], produced["printer_out"], true)
	compare("ctl_res", byKind["ctl_res"], produced["ctl_res"], true)
	return rep, nil
}

// canonicalWithoutSeqOfRecord strips the delivery seq from a
// recorded envelope msg (transport bookkeeping, not content).
func canonicalWithoutSeqOfRecord(rec contract.TranscriptRecord) string {
	var v map[string]any
	if err := json.Unmarshal(rec.Msg, &v); err != nil {
		return string(rec.Msg)
	}
	delete(v, "seq")
	out, err := json.Marshal(v)
	if err != nil {
		return string(rec.Msg)
	}
	return string(out)
}

// canonicalWithoutSeq is the canonical form of an envelope with the
// delivery seq dropped (transport bookkeeping, not message content).
func canonicalWithoutSeq(env contract.Envelope) string {
	b, _ := json.Marshal(env)
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		return string(b)
	}
	delete(v, "seq")
	out, err := json.Marshal(v)
	if err != nil {
		return string(b)
	}
	return string(out)
}

// canonicalOf is the canonical JSON form of a record's msg (or raw).
func canonicalOf(rec contract.TranscriptRecord) string {
	var v any
	if rec.Msg != nil {
		if err := json.Unmarshal(rec.Msg, &v); err != nil {
			return string(rec.Msg)
		}
	} else {
		v = map[string]any{"raw": rec.Raw}
	}
	return canonicalBytes(v)
}

// canonicalBytes is the canonical JSON form of any value.
func canonicalBytes(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	var round any
	if err := json.Unmarshal(b, &round); err != nil {
		return string(b)
	}
	out, err := json.Marshal(round)
	if err != nil {
		return string(b)
	}
	return string(out)
}
