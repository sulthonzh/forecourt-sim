// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bufio"
	"bytes"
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

// runGolden boots a station with the golden scenario, a controller
// client connected for the whole run, and advances the clock in 1000
// ms steps to 30000 ms. It returns the transcript bytes; the client
// reads to end-of-file first so every event the station produced is
// in the transcript.
func runGolden(t *testing.T, seed int64) ([]byte, int) {
	t.Helper()
	dir := t.TempDir()
	rec := filepath.Join(dir, "transcript.ndjson")
	opts := app.Options{
		ClockMode: "manual", Seed: seed, Scenario: "golden", Record: rec, DataDir: dir,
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

	conn, err := dialFCC(st.Addresses()["fcc"])
	if err != nil {
		t.Fatal(err)
	}
	for st.FCC().SubscriberCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// the client reads every frame until end-of-file
	clientEvents := make(chan int, 1)
	go func() {
		r := bufio.NewReader(conn)
		n := 0
		for {
			_, err := server.ReadFrame(r)
			if err != nil {
				break
			}
			n++
		}
		clientEvents <- n
	}()

	router := st.ControlRouter()
	for i := 0; i < 30; i++ {
		ms := int64(1000)
		router.Post("/clock", marshalInput(t, contract.ClockInput{AdvanceMS: &ms}), "")
	}

	// stop the station: listeners close, the accepted connections
	// close (the EOF the client reader needs), the transcript
	// flushes
	cancel()
	<-done

	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	// the reader drains every buffered frame and ends at the EOF the
	// shutdown close produced; only then may the test close its own
	// side. Closing first discards the frames a starved reader has
	// not drained yet, and the count would report a truncation, not
	// the station's behaviour.
	n := <-clientEvents
	conn.Close()
	return raw, n
}

func TestTranscriptDeterminismPerSeed(t *testing.T) {
	a, eventsA := runGolden(t, 2027)
	b, eventsB := runGolden(t, 2027)
	if eventsA == 0 || eventsA != eventsB {
		t.Fatalf("the connected client must see the same events both runs: %d vs %d", eventsA, eventsB)
	}
	la := strings.Split(strings.TrimSpace(string(a)), "\n")
	lb := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(la) != len(lb) {
		t.Fatalf("run transcripts differ in length: %d vs %d", len(la), len(lb))
	}
	// the header carries the seed; everything after it is byte equal
	if !bytes.Equal(a[bytes.Index(a, []byte("\n"))+1:], b[bytes.Index(b, []byte("\n"))+1:]) {
		// a one-bit failure hides the mechanism: report the first
		// differing record so a recurrence carries its own evidence
		for i := range la {
			if la[i] != lb[i] {
				x, y := la[i], lb[i]
				if len(x) > 240 {
					x = x[:240] + "..."
				}
				if len(y) > 240 {
					y = y[:240] + "..."
				}
				t.Fatalf("the same seed must produce byte-equal transcripts after the header; "+
					"first difference at record %d of %d:\n  run A: %s\n  run B: %s", i+1, len(la), x, y)
			}
		}
		t.Fatalf("the same seed must produce byte-equal transcripts after the header " +
			"(lengths equal, no single differing line found)")
	}
	// a transaction is in there
	found := false
	for _, line := range la {
		if strings.Contains(line, "event.transaction") {
			found = true
		}
	}
	if !found {
		t.Fatal("the golden run must produce a transaction event")
	}
}

func TestDifferentSeedDiverges(t *testing.T) {
	a, _ := runGolden(t, 2027)
	c, _ := runGolden(t, 2028)
	// the headers differ by design: they carry the seed
	headerA := a[:bytes.Index(a, []byte("\n"))]
	headerC := c[:bytes.Index(c, []byte("\n"))]
	if bytes.Equal(headerA, headerC) {
		t.Fatal("the headers of different seeds must differ")
	}
	if bytes.Equal(a[bytes.Index(a, []byte("\n"))+1:], c[bytes.Index(c, []byte("\n"))+1:]) {
		t.Fatal("a different seed must change the flow jitter and the event values")
	}
}

func dialFCC(addr string) (net.Conn, error) { return net.Dial("tcp", addr) }

func marshalInput(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
