// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestTranscriptHeaderPrecedesEarlyRequests: the transcript must
// always open with the header record. Before the fix, a client that
// reached a listener the moment it binds could have its frame
// recorded before Serve wrote the header (the captured flake: the
// transcript opened with fcc_in and replay rejected it). The window
// was the Serve goroutine's work after the last listener binds: the
// state capture and then the header write; the fix moved the header
// write ahead of the listeners, and this test is the net that holds
// it there. This test polls the listener addresses
// without sleeping (the five millisecond polls of the other e2e
// helpers usually skip the window) and completes one controller
// exchange the instant the fifth address appears, so every iteration
// attacks the race directly; the first record of each finished
// transcript must be the header.
func TestTranscriptHeaderPrecedesEarlyRequests(t *testing.T) {
	for i := 0; i < 25; i++ {
		dir := t.TempDir()
		rec := filepath.Join(dir, "transcript.ndjson")
		opts := app.Options{
			ClockMode: "manual", Seed: 2027, Speed: 1.0, Record: rec,
			Listen: app.Listen{
				FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
				Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
				Control: "127.0.0.1:0",
			},
		}
		st, err := app.Load("", opts)
		if err != nil {
			t.Fatalf("iteration %d: load: %v", i, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			_, _ = st.Serve(ctx)
			close(done)
		}()
		deadline := time.Now().Add(3 * time.Second)
		for len(st.Addresses()) < 5 {
			runtime.Gosched()
			if time.Now().After(deadline) {
				t.Fatalf("iteration %d: the listeners never came up", i)
			}
		}

		conn, err := net.Dial("tcp", st.Addresses()["fcc"])
		if err != nil {
			t.Fatalf("iteration %d: dial: %v", i, err)
		}
		req := contract.Envelope{V: 1, Type: "request.get_station", ID: "early-1", Ts: "2027-01-01T00:00:01.000Z", Data: json.RawMessage(`{}`)}
		if err := server.WriteFrame(conn, req); err != nil {
			t.Fatalf("iteration %d: write frame: %v", i, err)
		}
		r := bufio.NewReader(conn)
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := server.ReadFrame(r); err != nil {
			t.Fatalf("iteration %d: read frame: %v", i, err)
		}
		_ = conn.Close()
		cancel()
		<-done

		f, err := os.Open(rec)
		if err != nil {
			t.Fatalf("iteration %d: open transcript: %v", i, err)
		}
		line, err := bufio.NewReader(f).ReadBytes('\n')
		_ = f.Close()
		if err != nil {
			t.Fatalf("iteration %d: read first record: %v", i, err)
		}
		var first struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(line, &first); err != nil {
			t.Fatalf("iteration %d: first record is not json: %v", i, err)
		}
		if first.Kind != "header" {
			t.Fatalf("iteration %d: the transcript must open with the header, got %q", i, first.Kind)
		}
	}
}
