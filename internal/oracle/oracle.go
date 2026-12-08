package oracle

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// Reading is one gauge observation of a tank.
type Reading struct {
	VolumeML contract.VolumeML
	Ts       string // virtual clock timestamp of the sample
}

// staleAfter is the staleness threshold: 15 s of virtual time.
const staleAfter = int64(15000000000)

// Report reconciles every tank in the ledger against the gauge: its
// own arithmetic (opening plus deliveries minus sales) compared with
// the last gauge reading; variance is gauge minus expected; a reading
// older than 15 s of virtual time is stale.
func Report(ledger []contract.LedgerRecord, gauge map[string]Reading, nowNanos int64, epoch time.Time) contract.OracleReport {
	opening := map[string]contract.VolumeML{}
	delivered := map[string]contract.VolumeML{}
	sold := map[string]contract.VolumeML{}
	var tanks []string
	seen := map[string]bool{}
	record := func(id string) {
		if !seen[id] {
			seen[id] = true
			tanks = append(tanks, id)
		}
	}
	for _, rec := range ledger {
		record(rec.Tank)
		switch rec.Kind {
		case "opening":
			opening[rec.Tank] += rec.VolumeML
		case "delivery":
			delivered[rec.Tank] += rec.VolumeML
		case "sale":
			sold[rec.Tank] += rec.VolumeML
		}
	}
	sort.Strings(tanks)
	rep := contract.OracleReport{}
	for _, id := range tanks {
		expected := opening[id] + delivered[id] - sold[id]
		reading, known := gauge[id]
		gaugeTs := epoch.UTC().Format(contract.TsLayout)
		gaugeML := contract.VolumeML(0)
		stale := true
		if known {
			gaugeML = reading.VolumeML
			gaugeTs = reading.Ts
			if t, err := time.Parse(contract.TsLayout, reading.Ts); err == nil {
				age := nowNanos - t.Sub(epoch).Nanoseconds()
				stale = age > staleAfter
			}
		}
		rep.Tanks = append(rep.Tanks, contract.OracleTank{
			TankID:      id,
			OpeningML:   opening[id],
			DeliveredML: delivered[id],
			SoldML:      sold[id],
			ExpectedML:  expected,
			GaugeML:     gaugeML,
			VarianceML:  int64(gaugeML - expected),
			GaugeTs:     gaugeTs,
			Stale:       stale,
		})
	}
	return rep
}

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
