// SPDX-License-Identifier: Apache-2.0
package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
	"github.com/sulthonzh/forecourt-sim/internal/recording"
)

// TestCappedTranscriptStillReplays: the stop-and-signal ceiling never
// breaks the replay oracle (acceptance gate 9). The cap arms after
// the header plus one complete GET /healthz pair, the second /healthz
// pair is refused, Close still lands the end record, and the file
// replays with the surviving pair matched.
func TestCappedTranscriptStillReplays(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "transcript.ndjson")
	st, err := app.Load("", app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0,
		Record: path,
		Log:    oplog.New(&buf),
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	stop := func() { cancel(); <-done }
	defer stop()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	control := st.Addresses()["control"]
	healthz := func() int {
		res, err := http.Get("http://" + control + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	if code := healthz(); code != 200 {
		t.Fatalf("the first /healthz must answer 200, got %d", code)
	}
	// the synchronous 200 guarantees controlPairAt finished writing
	// the pair before the response was sent: no wait loop is needed
	// before arming the cap

	// the white-box setter (the internal test file's helper): the
	// ceiling equals the bytes already on disk, so every later
	// record is refused; the restore rides t.Cleanup
	t.Cleanup(app.SetMaxTranscriptBytesForTest(st.TranscriptBytesForTest()))

	if code := healthz(); code != 200 {
		t.Fatalf("the capped station must still answer 200, got %d", code)
	}
	stop()

	if got := strings.Count(buf.String(), "transcript_capped"); got != 1 {
		t.Fatalf("exactly one transcript_capped line must signal the stop, got %d:\n%s", got, buf.String())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	last := ""
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad transcript line %q: %v", line, err)
		}
		last = rec.Kind
	}
	if last != "end" {
		t.Fatalf("the capped file must still end on the end record, got %s", last)
	}
	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatalf("the capped transcript must replay: %v", err)
	}
	if rep.Mismatched != 0 || rep.Matched != 1 {
		t.Fatalf("the capped transcript must replay with the surviving pair matched: %+v", rep)
	}
}
