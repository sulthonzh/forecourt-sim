// SPDX-License-Identifier: Apache-2.0
package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// newTestTranscript builds a transcript writer with fixed stamp and
// seq functions.
func newTestTranscript(t *testing.T, path string) *transcript {
	t.Helper()
	tr, err := newTranscript(path, 2027, "2027-01-01T00:00:00.000Z", "golden", "realtime",
		contract.StationDocument{}, func() string { return "2027-01-01T00:00:01.000Z" }, func() int64 { return 2 }, nil, nil)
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

// TestTranscriptCeilingStopsAndSignals: past the ceiling recording
// stops at a record boundary (never a partial record), the dropped
// counter moves, the oplog carries transcript_capped, and the file
// still ends on the end record (Close bypasses the ceiling: a
// transcript without it would not replay).
func TestTranscriptCeilingStopsAndSignals(t *testing.T) {
	old := maxTranscriptBytes
	maxTranscriptBytes = 600
	t.Cleanup(func() { maxTranscriptBytes = old })

	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "t.ndjson")
	tr, err := newTranscript(path, 2027, "2027-01-01T00:00:00.000Z", "golden", "realtime",
		contract.StationDocument{}, func() string { return "2027-01-01T00:00:01.000Z" }, func() int64 { return 2 },
		nil, oplog.New(&buf))
	if err != nil {
		t.Fatal(err)
	}
	tr.Header()
	for i := 0; i < 50; i++ {
		tr.frame("disp_out", "dispenser", int64(i+1), contract.Envelope{Type: "response", V: 1, Ts: "2027-01-01T00:00:01.000Z", Seq: int64(i)})
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close must succeed: %v", err)
	}
	if got := lastKind(t, path); got != "end" {
		t.Fatalf("the file must still end on the end record, got %s", got)
	}
	if !strings.Contains(buf.String(), "transcript_capped") {
		t.Fatalf("the oplog must carry transcript_capped:\n%s", buf.String())
	}
	if tr.dropped == 0 {
		t.Fatal("the dropped counter must move past the ceiling")
	}
	// every line is a complete JSON object: never a partial record
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("no partial record may land: %q: %v", sc.Text(), err)
		}
	}
	if tr.records == 0 {
		t.Fatal("records under the ceiling must count")
	}
}

// SetMaxTranscriptBytesForTest arms the transcript ceiling for the
// replay test in the app_test package (the import cycle keeps
// internal/recording out of this file) and returns the restore
// func.
func SetMaxTranscriptBytesForTest(n int64) func() {
	old := maxTranscriptBytes
	maxTranscriptBytes = n
	return func() { maxTranscriptBytes = old }
}

// TranscriptBytesForTest reads the bytes-written counter under the
// recorder's lock.
func (s *Station) TranscriptBytesForTest() int64 {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	return s.rec.bytes
}

// TestCloseSyncSurfacesErrors: Close writes the end record, flushes
// and syncs, surfacing the flush and sync errors through the oplog
// (#85). The file is broken beneath the writer so every durability
// stage fails.
func TestCloseSyncSurfacesErrors(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "t.ndjson")
	tr, err := newTranscript(path, 2027, "2027-01-01T00:00:00.000Z", "golden", "realtime",
		contract.StationDocument{}, func() string { return "2027-01-01T00:00:01.000Z" }, func() int64 { return 2 },
		nil, oplog.New(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err == nil {
		t.Fatal("Close must surface the failing durability chain")
	}
	for _, want := range []string{"transcript_flush_error", "transcript_sync_error"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("the oplog must carry %s:\n%s", want, buf.String())
		}
	}
}

// TestTranscriptCeilingDefault pins the shipped transcript ceiling:
// 256 MiB. The mechanism test above injects a small value; this test
// fails the day the shipped value drifts.
func TestTranscriptCeilingDefault(t *testing.T) {
	if maxTranscriptBytes != 256<<20 {
		t.Fatalf("maxTranscriptBytes default: want 256 MiB, got %d", maxTranscriptBytes)
	}
}

// TestWriteByteErrorStopsTheRecord: a record whose marshaled form is
// exactly the bufio buffer size fills the buffer without a flush, so
// the newline's WriteByte is the first byte forced to the file
// (#277 item 2). When that write fails, the record must stop there
// with the write error and the counters must stay untouched, not
// count the record and surface the failure as a flush error after.
func TestWriteByteErrorStopsTheRecord(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "t.ndjson")
	tr, err := newTranscript(path, 2027, "2027-01-01T00:00:00.000Z", "golden", "realtime",
		contract.StationDocument{}, func() string { return "2027-01-01T00:00:01.000Z" }, func() int64 { return 2 },
		nil, oplog.New(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.f.Close(); err != nil {
		t.Fatal(err)
	}
	// size the record so its marshaled form is exactly the 4096-byte
	// bufio buffer: each Raw byte grows the line by one
	rec := contract.TranscriptRecord{Kind: "frame", Ts: "2027-01-01T00:00:01.000Z", Seq: 2}
	rec.Raw = "x"
	probe, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.Raw = strings.Repeat("x", 1+4096-len(probe))
	sized, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(sized) != 4096 {
		t.Fatalf("the record must marshal to exactly the bufio buffer size, got %d", len(sized))
	}
	tr.write(rec)
	if tr.records != 0 {
		t.Fatalf("a record whose newline write failed must not be counted, records=%d", tr.records)
	}
	if tr.bytes != 0 {
		t.Fatalf("a record whose newline write failed must not count bytes, bytes=%d", tr.bytes)
	}
	if !strings.Contains(buf.String(), "transcript_write_error") {
		t.Fatalf("the oplog must carry transcript_write_error:\n%s", buf.String())
	}
}
