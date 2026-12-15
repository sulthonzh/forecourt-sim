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
	"github.com/sulthonzh/forecourt-sim/internal/recording"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestDeviceResponsesAllRecordedAndReplay pins the device ports'
// recording parity: every response the wire sees - fresh, duplicate
// re-send, version-gate error - carries one output record, so the
// transcript replays with zero mismatches (the replay legs produce one
// output per input that yields a response).
func TestDeviceResponsesAllRecordedAndReplay(t *testing.T) {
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

	// three dispenser inputs: fresh, duplicate (same id), wrong version
	dc, err := net.Dial("tcp", st.Addresses()["dispenser"])
	if err != nil {
		t.Fatal(err)
	}
	dr := bufio.NewReader(dc)
	_ = dc.SetReadDeadline(time.Now().Add(3 * time.Second))
	status := json.RawMessage(`{"dispenser":"FP1"}`)
	dispReqs := []contract.Envelope{
		{V: 1, Type: "request.get_status", ID: "s1", Ts: "2027-01-01T00:00:01.000Z", Data: status},
		{V: 1, Type: "request.get_status", ID: "s1", Ts: "2027-01-01T00:00:01.000Z", Data: status},
		{V: 2, Type: "request.get_status", ID: "s3", Ts: "2027-01-01T00:00:01.000Z", Data: status},
	}
	for _, env := range dispReqs {
		if err := server.WriteFrame(dc, env); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := server.ReadFrame(dr); err != nil {
			t.Fatalf("dispenser response %d missing: %v", i, err)
		}
	}
	_ = dc.Close()

	// three payment inputs: fresh sale, duplicate (same id), wrong version
	pc, err := net.Dial("tcp", st.Addresses()["payment"])
	if err != nil {
		t.Fatal(err)
	}
	pr := bufio.NewReader(pc)
	_ = pc.SetReadDeadline(time.Now().Add(3 * time.Second))
	sale := json.RawMessage(`{"reference":"ref-p1","amount_minor":50000,"currency":"IDR","method":"card"}`)
	payReqs := []contract.Envelope{
		{V: 1, Type: "request.sale", ID: "p1", Ts: "2027-01-01T00:00:01.000Z", Data: sale},
		{V: 1, Type: "request.sale", ID: "p1", Ts: "2027-01-01T00:00:01.000Z", Data: sale},
		{V: 2, Type: "request.sale", ID: "p3", Ts: "2027-01-01T00:00:01.000Z", Data: sale},
	}
	for _, env := range payReqs {
		if err := server.WriteFrame(pc, env); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := server.ReadFrame(pr); err != nil {
			t.Fatalf("payment response %d missing: %v", i, err)
		}
	}
	_ = pc.Close()

	cancel()
	<-done

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dispIn, dispOutResp, payIn, payOutResp := 0, 0, 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		switch rec.Kind {
		case "disp_in":
			dispIn++
		case "pay_in":
			payIn++
		case "disp_out", "pay_out":
			var env contract.Envelope
			if err := json.Unmarshal(rec.Msg, &env); err != nil {
				t.Fatal(err)
			}
			if env.Type == "response" {
				if rec.Kind == "disp_out" {
					dispOutResp++
				} else {
					payOutResp++
				}
			}
		}
	}
	if dispIn != 3 || payIn != 3 {
		t.Fatalf("six device inputs must record six input records, got disp_in=%d pay_in=%d", dispIn, payIn)
	}
	if dispOutResp != 3 {
		t.Fatalf("the dispenser wire saw three responses (fresh, duplicate, version-gate error) and must record three disp_out response records, got %d", dispOutResp)
	}
	if payOutResp != 3 {
		t.Fatalf("the payment wire saw three responses (fresh, duplicate, version-gate error) and must record three pay_out response records, got %d", payOutResp)
	}
	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Inputs != 6 {
		t.Fatalf("the replay must drive six inputs, got %d", rep.Inputs)
	}
	if rep.Mismatched != 0 || rep.Matched != rep.Outputs {
		t.Fatalf("the device transcript must replay with zero mismatches: %+v", rep)
	}
}
