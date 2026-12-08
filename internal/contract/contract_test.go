package contract_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/jsonschema"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// contractSet loads every schema under contracts/v1.
func contractSet(t *testing.T) *jsonschema.Set {
	t.Helper()
	dir := filepath.Join(repoRoot(t), "contracts", "v1")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	set := jsonschema.NewSet()
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := set.Add(e.Name(), raw); err != nil {
			t.Fatalf("load %s: %v", e.Name(), err)
		}
	}
	return set
}

func readExample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "contracts", "v1", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// roundTrip marshals the decoded struct, decodes the bytes again and
// marshals once more; the two byte sequences must be equal. (The
// structs carry json.RawMessage fields, which compact on marshal, so
// struct equality is not the right check; bytes are.)
func roundTrip(t *testing.T, doc any) []byte {
	t.Helper()
	b1, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	fresh := doc
	if err := json.Unmarshal(b1, &fresh); err != nil {
		t.Fatalf("re-decode: %v", err)
	}
	b2, err := json.Marshal(fresh)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if string(b1) != string(b2) {
		t.Fatalf("round trip is not byte stable:\n%s\n%s", b1, b2)
	}
	return b1
}

func TestStationExample(t *testing.T) {
	set := contractSet(t)
	raw := readExample(t, "station.json")
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	errs := set.ValidateAt("station.json#/$defs/station", decoded)
	if len(errs) != 0 {
		t.Fatalf("station example does not validate: %s", strings.Join(errs, "; "))
	}
	var doc contract.StationDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("typed decode: %v", err)
	}
	if len(doc.FuellingPoints) != 4 {
		t.Fatalf("want 4 fuelling points, got %d", len(doc.FuellingPoints))
	}
	if len(doc.Tanks) != 3 {
		t.Fatalf("want 3 tanks, got %d", len(doc.Tanks))
	}
	if doc.Products[0].UnitPriceMinor != 10000 {
		t.Fatalf("want GAS95 price 10000, got %d", doc.Products[0].UnitPriceMinor)
	}
	roundTrip(t, &doc)
}
