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

	// inputs in (ts, seq) order; outputs recorded in the same order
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
	sort.SliceStable(outputs, func(i, j int) bool {
		if outputs[i].Ts != outputs[j].Ts {
			return outputs[i].Ts < outputs[j].Ts
		}
		return outputs[i].Seq < outputs[j].Seq
	})

	rep := Report{Inputs: len(inputs), Outputs: len(outputs)}
	memories := map[int64]*server.ConnMemory{}
	var produced []string
	canonicalEnvelope := func(env contract.Envelope) string {
		b, _ := json.Marshal(env)
		var v any
		_ = json.Unmarshal(b, &v)
		out, _ := json.Marshal(v)
		return string(out)
	}
	lastTs := int64(0)
	advanceTo := func(ts string) {
		if ts == "" {
			return
		}
		t, err := time.Parse(contract.TsLayout, ts)
		if err != nil {
			return
		}
		target := t.Sub(st.Clock().Epoch()).Nanoseconds()
		if target > lastTs {
			_ = st.Clock().Advance(time.Duration(target - lastTs))
			lastTs = target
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
				produced = append(produced, canonicalEnvelope(*resp))
			}
			for _, ev := range events {
				produced = append(produced, canonicalEnvelope(ev))
			}
		case "disp_in":
			var env contract.Envelope
			if err := json.Unmarshal(in.Msg, &env); err != nil {
				return rep, fmt.Errorf("disp_in msg: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			resp, events := st.Dispense(env, mem)
			if resp != nil {
				resp.Seq = st.NextSeq()
				produced = append(produced, canonicalEnvelope(*resp))
			}
			for _, ev := range events {
				ev.Seq = st.NextSeq()
				produced = append(produced, canonicalEnvelope(ev))
			}
		case "pay_in":
			var env contract.Envelope
			if err := json.Unmarshal(in.Msg, &env); err != nil {
				return rep, fmt.Errorf("pay_in msg: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			resp, events := st.Pay(env, mem)
			if resp != nil {
				resp.Seq = st.NextSeq()
				produced = append(produced, canonicalEnvelope(*resp))
			}
			for _, ev := range events {
				ev.Seq = st.NextSeq()
				produced = append(produced, canonicalEnvelope(ev))
			}
		case "printer_in":
			rawBytes, err := base64.StdEncoding.DecodeString(in.Raw)
			if err != nil {
				return rep, fmt.Errorf("printer_in raw: %w", err)
			}
			_ = st.NextSeq() // the input record consumed one sequence
			for _, rc := range st.Printer().Write(rawBytes) {
				produced = append(produced, canonicalBytes(rc))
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
				status, out = router.Get(req.Path)
			} else {
				status, out = router.Post(req.Path, []byte(req.Body))
			}
			produced = append(produced, canonicalBytes(map[string]any{"status": status, "body": out}))
		}
	}

	// advance to the end record's ts
	if end := records[len(records)-1]; end.Ts != "" {
		advanceTo(end.Ts)
	}

	// compare pairwise by canonical JSON
	for i := range outputs {
		if i >= len(produced) {
			rep.Mismatched++
			continue
		}
		rec := canonicalOf(outputs[i])
		prod := produced[i]
		if rec == prod {
			rep.Matched++
			continue
		}
		rep.Mismatched++
		rep.Details = append(rep.Details, Error{Kind: outputs[i].Kind, Recorded: rec, Produced: prod})
	}
	return rep, nil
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
