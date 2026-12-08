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

// header writes the first line: seed, epoch, scenario, fill mode and
// the station configuration.
func (t *transcript) header(seed int64, scenario, fillMode string, config contract.StationDocument) {
	seedCopy := seed
	t.write(contract.TranscriptRecord{
		Kind: "header", Ts: t.stamp(), Seq: t.seq(),
		Seed: &seedCopy, Epoch: epochConstant, Scenario: scenario, FillMode: fillMode,
		Config: &config,
	})
}

// end writes the last line: the final virtual time.
func (t *transcript) end() {
	t.write(contract.TranscriptRecord{Kind: "end", Ts: t.stamp(), Seq: t.seq()})
}

// Header writes the first line (Serve calls it once listeners are up).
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

// Close flushes and writes the end line.
func (t *transcript) Close() error {
	if t == nil {
		return nil
	}
	t.end()
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.w.Flush()
}

// frame records one outgoing wire envelope with its connection
// ordinal; the record's seq is the station wide delivery order (the
// wire frame's own seq lives inside msg), which gives replay a total
// order even when two frames carry identical wire seqs.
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
