package app

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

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
}

func newTranscript(path string, seed int64, epoch, scenario, fillMode string, doc contract.StationDocument, stamp func() string, seq func() int64) (*transcript, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &transcript{
		f: f, w: bufio.NewWriter(f), ords: map[string]map[int64]int64{},
		stamp: stamp, seq: seq, seed: seed, epoch: epoch,
		scenario: scenario, fillMode: fillMode, doc: doc,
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
		return
	}
	t.w.Write(b)
	t.w.WriteByte('\n')
	t.w.Flush()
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
		if b, err := json.Marshal(contract.TranscriptRecord{Kind: "end", Ts: t.stamp(), Seq: t.seq()}); err == nil {
			t.w.Write(b)
			t.w.WriteByte('\n')
		}
	}
	return t.w.Flush()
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
func (t *transcript) controlPairAt(ts, method, path string, body []byte, status int, resp any) {
	reqBody := json.RawMessage(body)
	if len(body) == 0 {
		reqBody = json.RawMessage(`{}`)
	}
	req, _ := json.Marshal(map[string]any{"method": method, "path": path, "body": reqBody})
	resBody, _ := json.Marshal(resp)
	res, _ := json.Marshal(map[string]any{"status": status, "body": json.RawMessage(resBody)})
	t.write(contract.TranscriptRecord{Kind: "ctl_req", Conn: 1, Ts: ts, Seq: t.seq(), Msg: req})
	t.write(contract.TranscriptRecord{Kind: "ctl_res", Conn: 1, Ts: ts, Seq: t.seq(), Msg: res})
}

// envData is the envelope as the msg field of a record.
func envData(env contract.Envelope) json.RawMessage {
	b, err := json.Marshal(env)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
