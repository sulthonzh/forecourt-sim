// SPDX-License-Identifier: Apache-2.0
package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestFccOutRecordedOncePerEmission pins the canonical recorder
// multiplicity on the controller surface: with two controller
// connections attached, one emitted output yields exactly one
// fcc_out record. The dispenser surface already records this shape
// (drainEngines: one record per event the surface emitted, not per
// subscriber); the replay engine produces the same shape, so a
// per-connection fan-out makes multi-connection transcripts
// unreplayable (the soak's structural artifact).
func TestFccOutRecordedOncePerEmission(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.ndjson")
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0,
		Record: path,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// two controller connections: two sinks on the fan-out
	fccAddr := st.Addresses()["fcc"]
	conns := make([]net.Conn, 2)
	readers := make([]*bufio.Reader, 2)
	for i := range conns {
		c, err := net.Dial("tcp", fccAddr)
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = c
		readers[i] = bufio.NewReader(c)
	}
	// a dial returns before the server's accept loop registers the
	// sink: wait until both subscribers are registered (the
	// fcc_test.go:262-270 pattern) before the first WriteFrame, or
	// the broadcast can miss a sink
	deadline = time.Now().Add(3 * time.Second)
	for st.FCC().SubscriberCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("subscribers did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// one dispatch event: request.set_price answers one response (to
	// the asking connection) and emits one event.price_changed
	// (broadcast to both)
	req := contract.Envelope{V: 1, Type: "request.set_price", ID: "r1",
		Ts:   "2027-01-01T00:00:01.000Z",
		Data: json.RawMessage(`{"product_id":"GAS95","unit_price_minor":10100}`)}
	if err := server.WriteFrame(conns[0], req); err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	}
	// the asking connection reads its response and the broadcast
	// event; the second connection reads the broadcast event
	for i := 0; i < 2; i++ {
		if _, err := server.ReadFrame(readers[0]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := server.ReadFrame(readers[1]); err != nil {
		t.Fatalf("event broadcast missing on the second connection: %v", err)
	}

	for _, c := range conns {
		_ = c.Close()
	}
	cancel()
	<-done

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	responses, events := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		if rec.Kind != "fcc_out" {
			continue
		}
		var env contract.Envelope
		if err := json.Unmarshal(rec.Msg, &env); err != nil {
			t.Fatal(err)
		}
		switch env.Type {
		case "response":
			responses++
		case "event.price_changed":
			events++
		}
	}
	if responses != 1 {
		t.Fatalf("one emitted response must yield one fcc_out record, got %d", responses)
	}
	if events != 1 {
		t.Fatalf("one emitted event must yield one fcc_out record, got %d (per-connection fan-out records one per subscriber)", events)
	}
}
