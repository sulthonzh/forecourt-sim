// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// TestScenarioArmedBeforeListenersBind: the station must finish its
// startup (state capture, scenario arming, engine arming) before the
// listeners bind: a client that observes a bound port and starts
// advancing the clock must meet a fully armed station. Before the fix
// Serve bound the listeners first and armed the scenario and the flow
// ticker after; under scheduler pressure a caller could advance the
// clock through the whole run before the arming landed, so the golden
// scenario fired nothing - the zero-event flake in the determinism
// test, the byte-order variant a cold reader hit, and the
// golden-scenario and metrics tests failing under load are all this
// one window. This test attacks the window directly: it spins
// without sleeping, advances 30000 ms in one call the instant the
// fifth address appears, and requires the golden sale to have
// happened. Every iteration must pass.
func TestScenarioArmedBeforeListenersBind(t *testing.T) {
	for i := 0; i < 25; i++ {
		dir := t.TempDir()
		rec := filepath.Join(dir, "transcript.ndjson")
		opts := app.Options{
			ClockMode: "manual", Seed: 2027, Scenario: "golden", Record: rec,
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
		deadline := time.Now().Add(5 * time.Second)
		for len(st.Addresses()) < 5 {
			if time.Now().After(deadline) {
				t.Fatalf("iteration %d: listeners did not start", i)
			}
			runtime.Gosched()
		}
		// one advance of the whole run, immediately: no dial, no
		// sleep, no subscriber - nothing but the clock
		router := st.ControlRouter()
		ms := int64(30000)
		body, err := json.Marshal(contract.ClockInput{AdvanceMS: &ms})
		if err != nil {
			t.Fatal(err)
		}
		router.Post("/clock", body, "")
		cancel()
		<-done

		raw, err := os.ReadFile(rec)
		if err != nil {
			t.Fatalf("iteration %d: transcript: %v", i, err)
		}
		text := string(raw)
		if !strings.Contains(text, "event.transaction") {
			t.Fatalf("iteration %d: the golden sale must fire when the clock "+
				"advances the moment the listeners bind; transcript:\n%s", i, truncate(text, 400))
		}
		if !strings.Contains(text, "\"kind\":\"end\"") {
			t.Fatalf("iteration %d: the transcript must close with the end record", i)
		}
	}
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
