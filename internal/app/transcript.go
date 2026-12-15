// SPDX-License-Identifier: Apache-2.0
package app

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// maxTranscriptBytes is the transcript byte ceiling: past it,
// recording stops at a record boundary (never a partial record) and
// the file stays valid replayable NDJSON. The end record bypasses
// the ceiling: a transcript without it would not replay. Package
// var so tests can shorten it; external rotation is the operator
// duty (RUNBOOK), the ceiling is the safety net.
var maxTranscriptBytes int64 = 256 << 20

// transcript is the station's transcript writer (one JSON object per
// line, header first, end last). The recording package reads the same
// format; the writer lives here so the hooks carry no import cycle.
type transcript struct {
	mu       sync.Mutex
	closed   bool
	f        *os.File
	w        *bufio.Writer
	ords     map[string]map[int64]int64
	stamp    func() string // virtual clock time
	seq      func() int64  // station wide sequence for non wire records
	seed     int64
	epoch    string
	scenario string
	fillMode string
	doc      contract.StationDocument

	// m is the station metrics (nil outside a station: the tests);
	// log is the oplog (nil stays silent): the write errors and the
	// cap crossing surface instead of vanishing.
	m   *stationMetrics
	log *oplog.Logger

	records int64
	bytes   int64
	dropped int64
	capped  bool
}

func newTranscript(path string, seed int64, epoch, scenario, fillMode string, doc contract.StationDocument, stamp func() string, seq func() int64, m *stationMetrics, log *oplog.Logger) (*transcript, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &transcript{
		f: f, w: bufio.NewWriter(f), ords: map[string]map[int64]int64{},
		stamp: stamp, seq: seq, seed: seed, epoch: epoch,
		scenario: scenario, fillMode: fillMode, doc: doc,
		m: m, log: log,
	}, nil
}

func (t *transcript) write(rec contract.TranscriptRecord) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		// the end record is already the last line; a straggler
		// write (a frame from a goroutine that had not yet seen
		// the stop) must not land after it, or replay refuses the
		// file exactly as if the station had been killed
		return
	}
	b, err := json.Marshal(rec)
	if err != nil {
		// a record that cannot render surfaces, never vanishes
		t.log.Log("error", "transcript_marshal_error", map[string]any{"kind": rec.Kind, "error": err.Error()})
		return
	}
	if t.capped {
		t.dropped++
		if t.m != nil {
			t.m.transcriptDrop()
		}
		return
	}
	if t.bytes+int64(len(b))+1 > maxTranscriptBytes {
		// the ceiling: recording stops at this record boundary
		// (never a partial record); the end record at Close still
		// lands, so the file stays replayable
		t.capped = true
		t.dropped++
		if t.m != nil {
			t.m.transcriptDrop()
		}
		t.log.Log("warn", "transcript_capped", map[string]any{"ceiling_bytes": maxTranscriptBytes})
		return
	}
	if _, err := t.w.Write(b); err != nil {
		t.log.Log("error", "transcript_write_error", map[string]any{"error": err.Error()})
		return
	}
	if err := t.w.WriteByte('\n'); err != nil {
		// the record boundary is part of the write: a failed newline
		// must stop the record here (counters untouched), with the
		// Flush check below as the backstop for the rest
		t.log.Log("error", "transcript_write_error", map[string]any{"error": err.Error()})
		return
	}
	t.records++
	t.bytes += int64(len(b)) + 1
	if t.m != nil {
		t.m.transcriptRecord()
		t.m.transcriptBytesN(int64(len(b)) + 1)
	}
	if err := t.w.Flush(); err != nil {
		t.log.Log("error", "transcript_flush_error", map[string]any{"error": err.Error()})
		return
	}
}

// ordinal maps one connection to its accept-order ordinal per listener.
func (t *transcript) ordinal(listener string, connID int64) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ords[listener] == nil {
		t.ords[listener] = map[int64]int64{}
	}
	if o, seen := t.ords[listener][connID]; seen {
		return o
	}
	o := int64(len(t.ords[listener]) + 1)
	t.ords[listener][connID] = o
	return o
}

// Header writes the first line (Serve calls it before the listeners).
// Its seq is nominal (1) and consumes no station sequence: the replay
// never processes the header.
func (t *transcript) Header() {
	if t == nil {
		return
	}
	seedCopy := t.seed
	t.write(contract.TranscriptRecord{
		Kind: "header", Ts: t.stamp(), Seq: 1,
		Seed: &seedCopy, Epoch: t.epoch, Scenario: t.scenario, FillMode: t.fillMode,
		Config: &t.doc,
	})
}

// Close writes the end line and flushes it, all in one critical
// section with the closed flag: a write that races the close either
// lands before the end line (the lock orders it) or is refused in
// write. The end record stays last, which is what makes a clean
// stop's transcript replayable.
func (t *transcript) Close() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.closed = true
		// the end record bypasses the ceiling: replay refuses a
		// transcript without it
		if b, err := json.Marshal(contract.TranscriptRecord{Kind: "end", Ts: t.stamp(), Seq: t.seq()}); err == nil {
			t.w.Write(b)
			t.w.WriteByte('\n')
		} else {
			t.log.Log("error", "transcript_marshal_error", map[string]any{"kind": "end", "error": err.Error()})
		}
	}
	ferr := t.w.Flush()
	if ferr != nil {
		t.log.Log("error", "transcript_flush_error", map[string]any{"error": ferr.Error()})
	}
	// the durability tail of the end record: the bytes reach disk
	// before Close reports success (#85)
	serr := t.f.Sync()
	if serr != nil {
		t.log.Log("error", "transcript_sync_error", map[string]any{"error": serr.Error()})
	}
	if ferr != nil {
		return ferr
	}
	return serr
}

// frame records one outgoing wire envelope; the record's seq is the
// station wide delivery order (the wire frame's own seq lives inside
// msg), which gives replay a total order even when two frames carry
// identical wire seqs. Multiplicity contract: the controller surface
// calls frame once per emitted output (fcc.Hooks OnEmit, connID 0),
// not once per receiving connection, so a transcript holds exactly
// one fcc_out record per response and per event regardless of
// connection count - the shape the replay engine produces. A
// transcript recorded by an older binary with several controller
// connections carries one fcc_out record per connection and is not
// replay-comparable: the documented incompatibility (RUNBOOK Task
// 11). No format change and no header version bump: the record kinds
// and fields are unchanged, only the fcc_out multiplicity.
func (t *transcript) frame(kind, listener string, connID int64, env contract.Envelope) {
	t.write(contract.TranscriptRecord{
		Kind: kind, Conn: t.ordinal(listener, connID), Ts: env.Ts, Seq: t.seq(),
		Msg: envData(env),
	})
}

// frameIn records one incoming frame at the station's receive time
// (the client's claimed ts is not the station's clock).
func (t *transcript) frameIn(kind, listener string, connID int64, env contract.Envelope) {
	t.write(contract.TranscriptRecord{
		Kind: kind, Conn: t.ordinal(listener, connID), Ts: t.stamp(), Seq: t.seq(),
		Msg: envData(env),
	})
}

// raw records printer bytes (base64 in raw).
func (t *transcript) raw(kind, listener string, connID int64, b []byte) {
	t.write(contract.TranscriptRecord{
		Kind: kind, Conn: t.ordinal(listener, connID), Ts: t.stamp(), Seq: t.seq(),
		Raw: base64.StdEncoding.EncodeToString(b),
	})
}

// receipt records one rendered receipt as printer_out.
func (t *transcript) receipt(listener string, connID int64, rc contract.Receipt) {
	b, _ := json.Marshal(rc)
	t.write(contract.TranscriptRecord{
		Kind: "printer_out", Conn: t.ordinal(listener, connID), Ts: t.stamp(), Seq: t.seq(), Msg: b,
	})
}

// controlPairAt records one control request and its response, both at
// the pre-call station time (a clock POST moves time during the call).
// rid is the request's X-Request-Id value (empty when absent).
func (t *transcript) controlPairAt(ts, method, path, rid string, body []byte, status int, resp any) {
	reqBody := json.RawMessage(body)
	if len(body) == 0 {
		reqBody = json.RawMessage(`{}`)
	}
	req, _ := json.Marshal(map[string]any{"method": method, "path": path, "body": reqBody})
	resBody, _ := json.Marshal(resp)
	res, _ := json.Marshal(map[string]any{"status": status, "body": json.RawMessage(resBody)})
	// rid rides on the record, not inside msg: the replay's pairwise
	// comparison reads msg only, so the optional field is replay-safe
	t.write(contract.TranscriptRecord{Kind: "ctl_req", Conn: 1, Ts: ts, Seq: t.seq(), Msg: req, Rid: rid})
	t.write(contract.TranscriptRecord{Kind: "ctl_res", Conn: 1, Ts: ts, Seq: t.seq(), Msg: res, Rid: rid})
}

// envData is the envelope as the msg field of a record.
func envData(env contract.Envelope) json.RawMessage {
	b, err := json.Marshal(env)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
