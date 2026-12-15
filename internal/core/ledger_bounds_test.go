// SPDX-License-Identifier: Apache-2.0
package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// TestLedgerCeilingStopsAndSignals: past the ceiling the ledger file
// stops growing at a record boundary (never a partial record) and
// one ledger_capped line signals the stop (SEC-6).
func TestLedgerCeilingStopsAndSignals(t *testing.T) {
	old := maxLedgerBytes
	maxLedgerBytes = 400
	t.Cleanup(func() { maxLedgerBytes = old })

	var buf bytes.Buffer
	s, err := Load(defaultDoc(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Log = oplog.New(&buf)
	for i := 0; i < 40; i++ {
		s.appendLedger(contract.LedgerRecord{Kind: "delivery", Tank: "T1", VolumeML: contract.VolumeML(1000 + i)})
	}
	raw, err := os.ReadFile(filepath.Join(s.dataDir, "ledger.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) >= 40 {
		t.Fatalf("the file must stop growing at the ceiling, got %d lines", len(lines))
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		t.Fatal("the file must end on a complete record: a partial line must never land")
	}
	for _, line := range lines {
		var rec contract.LedgerRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("no partial record may land: %q: %v", line, err)
		}
	}
	if got := strings.Count(buf.String(), "ledger_capped"); got != 1 {
		t.Fatalf("exactly one ledger_capped line must signal the stop, got %d:\n%s", got, buf.String())
	}
	// the in-memory ledger keeps recording (the snapshots)
	if len(s.ledger) != 40+3 {
		t.Fatalf("the in-memory ledger must keep every record, got %d", len(s.ledger))
	}
}

// TestLedgerOpenErrorSurfaces: an OpenFile failure (the data
// directory path is a file) surfaces through the oplog instead of
// vanishing (the OBS-3 class).
func TestLedgerOpenErrorSurfaces(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	s, err := Load(defaultDoc(), blocked)
	if err != nil {
		t.Fatal(err)
	}
	s.Log = oplog.New(&buf)
	s.appendLedger(contract.LedgerRecord{Kind: "delivery", Tank: "T1", VolumeML: 1000})
	if !strings.Contains(buf.String(), "ledger_open_error") {
		t.Fatalf("the open error must surface through the oplog:\n%s", buf.String())
	}
}

// TestLedgerCeilingDefault pins the shipped ledger ceiling: 256 MiB.
func TestLedgerCeilingDefault(t *testing.T) {
	if maxLedgerBytes != 256<<20 {
		t.Fatalf("maxLedgerBytes default: want 256 MiB, got %d", maxLedgerBytes)
	}
}
