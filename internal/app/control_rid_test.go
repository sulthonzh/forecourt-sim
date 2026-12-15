// SPDX-License-Identifier: Apache-2.0
package app_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/recording"
)

// TestControlRequestIDRecordedAndReplayable: a rid-bearing control
// request lands the id on both transcript records (ctl_req and
// ctl_res each carry the optional rid field), and the transcript
// stays replayable: the replay engine ignores the additive field and
// the pairwise comparison reads only the record msg.
func TestControlRequestIDRecordedAndReplayable(t *testing.T) {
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
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.Header.Set("X-Request-Id", "rid-e2e-1")
	rec := httptest.NewRecorder()
	st.ControlRouter().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("healthz: %d", rec.Code)
	}
	cancel()
	<-done
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rids := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("transcript line %q: %v", line, err)
		}
		kind, _ := m["kind"].(string)
		if kind == "ctl_req" || kind == "ctl_res" {
			if rid, _ := m["rid"].(string); rid != "rid-e2e-1" {
				t.Fatalf("%s must carry the request id rid-e2e-1, got %v", kind, m["rid"])
			}
			rids++
		}
	}
	if rids != 2 {
		t.Fatalf("one recorded request must land exactly one ctl_req and one ctl_res record, got %d rid-bearing records", rids)
	}
	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mismatched != 0 || rep.Matched != rep.Outputs {
		t.Fatalf("a rid-bearing transcript must replay clean: %+v", rep)
	}
}
