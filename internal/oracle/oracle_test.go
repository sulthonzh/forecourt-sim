// SPDX-License-Identifier: Apache-2.0
// Package oracle reconciles tank stock independently: it is a pure
// function of the ledger and the gauge readings and shares no code
// with the station core.
package oracle

import (
	"testing"
	"time"

	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

func epoch() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

// sourceFile is one parsed package file with its import list.
type sourceFile struct {
	name    string
	imports []string
}

// packageFiles parses the non-test Go files of a package directory.
func packageFiles(dir string) ([]sourceFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []sourceFile
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			return nil, err
		}
		sf := sourceFile{name: name}
		for _, imp := range f.Imports {
			sf.imports = append(sf.imports, strings.Trim(imp.Path.Value, `"`))
		}
		out = append(out, sf)
	}
	return out, nil
}

func tsAt(offset time.Duration) string {
	return epoch().Add(offset).UTC().Format(contract.TsLayout)
}

func ledgerWorked() []contract.LedgerRecord {
	return []contract.LedgerRecord{
		{Kind: "opening", Tank: "T1", VolumeML: 20000000},
		{Kind: "delivery", Tank: "T1", VolumeML: 10000000},
		{Kind: "sale", Tank: "T1", VolumeML: 12500000},
	}
}

func TestWorkedExampleVarianceZero(t *testing.T) {
	gauge := map[string]Reading{"T1": {VolumeML: 17500000, Ts: tsAt(0)}}
	rep := Report(ledgerWorked(), gauge, 0, epoch())
	if len(rep.Tanks) != 1 {
		t.Fatalf("want one tank row, got %d", len(rep.Tanks))
	}
	row := rep.Tanks[0]
	if row.TankID != "T1" || row.OpeningML != 20000000 || row.DeliveredML != 10000000 || row.SoldML != 12500000 {
		t.Fatalf("row arithmetic: %+v", row)
	}
	if row.ExpectedML != 17500000 || row.VarianceML != 0 || row.Stale {
		t.Fatalf("want expected 17500000 variance 0 fresh, got %+v", row)
	}
}

func TestVarianceNegative(t *testing.T) {
	gauge := map[string]Reading{"T1": {VolumeML: 17400000, Ts: tsAt(0)}}
	rep := Report(ledgerWorked(), gauge, 0, epoch())
	// the plan's table says -10000 here, but its own formula
	// (variance = gauge - expected) gives -100000; the formula wins
	if rep.Tanks[0].VarianceML != -100000 {
		t.Fatalf("want variance -100000, got %d", rep.Tanks[0].VarianceML)
	}
}

func TestStaleBeyondFifteenSeconds(t *testing.T) {
	// the gauge reading is 20 s old; now is 21 s into the run
	gauge := map[string]Reading{"T1": {VolumeML: 17500000, Ts: tsAt(0)}}
	rep := Report(ledgerWorked(), gauge, 21000000000, epoch())
	if !rep.Tanks[0].Stale {
		t.Fatalf("a 20 s old reading must be stale at 21 s: %+v", rep.Tanks[0])
	}
	// a 10 s old reading at 15 s is not
	gauge["T1"] = Reading{VolumeML: 17500000, Ts: tsAt(5 * time.Second)}
	rep = Report(ledgerWorked(), gauge, 15000000000, epoch())
	if rep.Tanks[0].Stale {
		t.Fatalf("a 10 s old reading must be fresh at 15 s: %+v", rep.Tanks[0])
	}
}

func TestOpeningOnly(t *testing.T) {
	ledger := []contract.LedgerRecord{{Kind: "opening", Tank: "T2", VolumeML: 20000000}}
	gauge := map[string]Reading{"T2": {VolumeML: 20000000, Ts: tsAt(0)}}
	rep := Report(ledger, gauge, 0, epoch())
	row := rep.Tanks[0]
	if row.ExpectedML != 20000000 || row.VarianceML != 0 || row.Stale {
		t.Fatalf("opening only: %+v", row)
	}
}

func TestImportGuard(t *testing.T) {
	// the oracle shares no code with the station internals
	banned := map[string]bool{
		"github.com/sulthonzh/forecourt-sim/internal/core":      true,
		"github.com/sulthonzh/forecourt-sim/internal/fp":        true,
		"github.com/sulthonzh/forecourt-sim/internal/dispenser": true,
	}
	files, err := packageFiles(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		for _, imp := range f.imports {
			if banned[imp] {
				t.Fatalf("%s imports %s: the oracle must not", f.name, imp)
			}
		}
	}
}
