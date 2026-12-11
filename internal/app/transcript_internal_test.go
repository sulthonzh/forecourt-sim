package app

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// newTestTranscript builds a transcript writer with fixed stamp and
// seq functions.
func newTestTranscript(t *testing.T, path string) *transcript {
	t.Helper()
	tr, err := newTranscript(path, 2027, "2027-01-01T00:00:00.000Z", "golden", "realtime",
		contract.StationDocument{}, func() string { return "2027-01-01T00:00:01.000Z" }, func() int64 { return 2 })
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// lastKind reads the file and returns the kind of its last record.
func lastKind(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	last := ""
	for sc.Scan() {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("bad transcript line %q: %v", sc.Text(), err)
		}
		last = rec.Kind
	}
	return last
}

// TestWriteAfterCloseRefused: the end record is the last line of a
// clean transcript (replay refuses anything after it, the same
// refusal as a kill -9 file). A write that races the close (a frame
// from a straggler goroutine: a device handler or a control request
// that had not yet seen the stop) must be refused, not appended
// after the end.
func TestWriteAfterCloseRefused(t *testing.T) {
	path := t.TempDir() + "/t.ndjson"
	tr := newTestTranscript(t, path)
	tr.Header()
	tr.write(contract.TranscriptRecord{Kind: "ctl_req", Ts: "2027-01-01T00:00:01.000Z", Seq: 2})
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	// the straggler: writes after the close returned
	tr.write(contract.TranscriptRecord{Kind: "ctl_res", Ts: "2027-01-01T00:00:01.000Z", Seq: 3})

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var n int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		n++
	}
	if n != 3 {
		t.Fatalf("want 3 lines (header, record, end), got %d", n)
	}
	if k := lastKind(t, path); k != "end" {
		t.Fatalf("the end record must stay last, got %q", k)
	}
}
