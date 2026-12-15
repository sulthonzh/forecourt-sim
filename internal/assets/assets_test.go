// SPDX-License-Identifier: Apache-2.0
package assets_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/assets"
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

// canonical encodes a JSON document in its compact form so two files
// with equal content compare equal.
func canonical(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEmbeddedStationEqualsTheContractExample(t *testing.T) {
	example, err := os.ReadFile(filepath.Join(repoRoot(t), "contracts", "v1", "examples", "station.json"))
	if err != nil {
		t.Fatal(err)
	}
	if canonical(t, assets.StationDefault) != canonical(t, example) {
		t.Fatal("the embedded default station must equal contracts/v1/examples/station.json")
	}
}

func TestEmbeddedScenarioValidates(t *testing.T) {
	set := jsonschema.NewSet()
	dir := filepath.Join(repoRoot(t), "contracts", "v1")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	var scenario map[string]any
	if err := json.Unmarshal(assets.Golden, &scenario); err != nil {
		t.Fatal(err)
	}
	errs := set.ValidateAt("control.json#/$defs/scenario", scenario)
	if len(errs) != 0 {
		t.Fatalf("golden scenario: %s", strings.Join(errs, "; "))
	}
}
