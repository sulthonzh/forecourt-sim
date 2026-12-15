// SPDX-License-Identifier: Apache-2.0
package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// probeConn is a stand-in device connection whose WriteFrame runs the
// observation closure exactly when the broadcast write happens: the
// seam the record-before-broadcast order is pinned at.
type probeConn struct {
	id   int64
	onEv func(env contract.Envelope)
}

func (c *probeConn) WriteFrame(env contract.Envelope) error {
	if c.onEv != nil {
		c.onEv(env)
	}
	return nil
}

func (c *probeConn) ID() int64 { return c.id }

func (c *probeConn) Close() error { return nil }

// eventRecordedAtWriteTime reads the transcript file and reports
// whether the event's output record is already on disk (the writer
// flushes per line, so presence at write time is the ordering fact).
func eventRecordedAtWriteTime(t *testing.T, path, kind string, env contract.Envelope) bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("transcript line %q: %v", line, err)
		}
		if rec.Kind != kind {
			continue
		}
		var got contract.Envelope
		if err := json.Unmarshal(rec.Msg, &got); err != nil {
			t.Fatalf("record msg %q: %v", rec.Msg, err)
		}
		if got.Seq == env.Seq && got.Type == env.Type {
			return true
		}
	}
	return false
}

// runEventSeam drives one device frame whose event broadcast lands on
// a probe connection and asserts the event's record was already
// flushed when the broadcast write happened.
func runEventSeam(t *testing.T, surface string) {
	t.Helper()
	path := t.TempDir() + "/transcript.ndjson"
	opts := Options{ClockMode: "manual", Seed: 2027, Speed: 1.0, Record: path}
	st, err := Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	var saw contract.Envelope
	conn := &probeConn{id: 1, onEv: func(env contract.Envelope) {
		if strings.HasPrefix(env.Type, "event.") {
			saw = env
			kind := "disp_out"
			if surface == "payment" {
				kind = "pay_out"
			}
			seen = eventRecordedAtWriteTime(t, path, kind, env)
		}
	}}
	mem := server.NewConnMemory()
	if surface == "dispenser" {
		st.dispConns.add(conn)
		// authorise first (state stays IDLE, no event), then
		// nozzle_up: the IDLE to FILLING transition is what the
		// event loop broadcasts
		auth := contract.Envelope{
			V: 1, Type: "request.authorise", ID: "seam-d1", Ts: "2027-01-01T00:00:00.000Z",
			Data: json.RawMessage(`{"fuelling_point":"FP1","nozzle":"FP1.1","user_id":"cashier-1","preset":{"kind":"volume","volume_ml":10000}}`),
		}
		st.deviceFrame(conn, auth, mem)
		env := contract.Envelope{
			V: 1, Type: "request.nozzle_up", ID: "seam-d2", Ts: "2027-01-01T00:00:00.000Z",
			Data: json.RawMessage(`{"fuelling_point":"FP1"}`),
		}
		st.deviceFrame(conn, env, mem)
	} else {
		st.payConns.add(conn)
		// qr_present emits its qris_status event synchronously, so
		// one frame carries the event through the broadcast loop
		env := contract.Envelope{
			V: 1, Type: "request.qr_present", ID: "seam-p", Ts: "2027-01-01T00:00:00.000Z",
			Data: json.RawMessage(`{"reference":"seam-p","amount_minor":50000}`),
		}
		st.paymentFrame(conn, env, mem)
	}
	if !seen {
		t.Fatalf("%s: the broadcast event's record must already sit in the transcript when the wire write happens (record precedes broadcast); saw event seq %d type %s", surface, saw.Seq, saw.Type)
	}
}

// TestDispenserEventRecordedBeforeBroadcast: the transcript record of
// a device event lands before the event is broadcast, so a subscriber
// reading the wire never observes an event whose record is missing.
func TestDispenserEventRecordedBeforeBroadcast(t *testing.T) {
	runEventSeam(t, "dispenser")
}

// TestPaymentEventRecordedBeforeBroadcast: the payment twin of the
// dispenser seam.
func TestPaymentEventRecordedBeforeBroadcast(t *testing.T) {
	runEventSeam(t, "payment")
}
