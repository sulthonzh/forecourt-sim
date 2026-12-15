// SPDX-License-Identifier: Apache-2.0
package jsonschema_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/jsonschema"
)

func mustDoc(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("schema decode: %v", err)
	}
	return m
}

func mustVal(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("value decode: %v", err)
	}
	return v
}

func wantResult(t *testing.T, errs []string, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if len(errs) != 0 {
			t.Fatalf("want ok, got errors: %s", strings.Join(errs, "; "))
		}
		return
	}
	joined := strings.Join(errs, "; ")
	if len(errs) == 0 || !strings.Contains(joined, wantErr) {
		t.Fatalf("want error mentioning %q, got: %s", wantErr, joined)
	}
}

func TestValidateTable(t *testing.T) {
	objectA := `{"type":"object","required":["a"],"properties":{"a":{"type":"integer","minimum":1}}}`
	cases := []struct {
		name    string
		schema  string
		value   string
		wantErr string
	}{
		{"minimum ok", objectA, `{"a":1}`, ""},
		{"minimum low", objectA, `{"a":0}`, "minimum"},
		{"required missing", objectA, `{}`, "required"},
		{"additionalProperties", `{"type":"object","additionalProperties":false,"properties":{"a":{}}}`, `{"a":1,"b":2}`, "additionalProperties"},
		{"enum ok", `{"enum":["IDR"]}`, `"IDR"`, ""},
		{"enum bad", `{"enum":["IDR"]}`, `"USD"`, "enum"},
		{"pattern ok", `{"type":"string","pattern":"^[A-Z]+$"}`, `"AB"`, ""},
		{"pattern bad", `{"type":"string","pattern":"^[A-Z]+$"}`, `"ab1"`, "pattern"},
		{"root ref ok", `{"$defs":{"m":{"type":"integer"}},"$ref":"#/$defs/m"}`, `3`, ""},
		{"string bounds ok", `{"type":"string","minLength":2,"maxLength":3}`, `"ab"`, ""},
		{"string short", `{"type":"string","minLength":2,"maxLength":3}`, `"a"`, "minLength"},
		{"string long", `{"type":"string","minLength":2,"maxLength":3}`, `"abcd"`, "maxLength"},
		{"const ok", `{"const":3}`, `3`, ""},
		{"const bad", `{"const":3}`, `4`, "const"},
		{"items ok", `{"type":"array","items":{"type":"integer"},"minItems":2}`, `[1,2]`, ""},
		{"items few", `{"type":"array","items":{"type":"integer"},"minItems":2}`, `[1]`, "minItems"},
		{"items element", `{"type":"array","items":{"type":"integer"},"minItems":2}`, `[1,"a"]`, "type"},
		{"number minimum ok", `{"type":"number","minimum":0.5}`, `0.6`, ""},
		{"number minimum bad", `{"type":"number","minimum":0.5}`, `0.4`, "minimum"},
		{"maximum", `{"type":"integer","maximum":5}`, `6`, "maximum"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := jsonschema.ValidateSchema(mustDoc(t, tc.schema), nil, mustVal(t, tc.value))
			wantResult(t, errs, tc.wantErr)
		})
	}
}

func TestCrossFileRef(t *testing.T) {
	set := jsonschema.NewSet()
	common := `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"common.json",
		"$defs":{"minorUnits":{"type":"integer","minimum":0}}}`
	if err := set.Add("common.json", []byte(common)); err != nil {
		t.Fatal(err)
	}
	ref := `{"$ref":"common.json#/$defs/minorUnits"}`
	wantResult(t, jsonschema.ValidateSchema(mustDoc(t, ref), set, mustVal(t, `-1`)), "minimum")
	wantResult(t, jsonschema.ValidateSchema(mustDoc(t, ref), set, mustVal(t, `5`)), "")
}

func TestUnknownKeywordIsALoadError(t *testing.T) {
	errs := jsonschema.ValidateSchema(mustDoc(t, `{"type":"array","minItemsX":1}`), nil, mustVal(t, `[]`))
	wantResult(t, errs, "minItemsX")
}

func TestUniqueDefRejectsDuplicates(t *testing.T) {
	set := jsonschema.NewSet()
	if err := set.Add("a.json", []byte(`{"$defs":{"x":{"type":"string"}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := set.Add("b.json", []byte(`{"$defs":{"x":{"type":"string"}}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := set.UniqueDef("x"); err == nil {
		t.Fatal("want an error for a def defined in two files")
	}
	if err := set.Add("c.json", []byte(`{"$defs":{"y":{"type":"string"}}}`)); err != nil {
		t.Fatal(err)
	}
	f, _, err := set.UniqueDef("y")
	if err != nil || f != "c.json" {
		t.Fatalf("want y in c.json, got %s, %v", f, err)
	}
}

// TestContractSchemasLoad loads every schema file under contracts/v1.
// The files land in steps S3 to S6; before that the check is vacuous.
func TestContractSchemasLoad(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "contracts", "v1")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		t.Log("contracts/v1 does not exist yet; nothing to load")
		return
	}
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
}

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

// TestAddRejectsDuplicateDocumentNames: a second Add of a document
// name must error, not silently overwrite (wave 2a). The first
// document must stay authoritative after the rejected Add.
func TestAddRejectsDuplicateDocumentNames(t *testing.T) {
	set := jsonschema.NewSet()
	if err := set.Add("dup.json", []byte(`{"$defs":{"x":{"type":"string"}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := set.Add("dup.json", []byte(`{"$defs":{"x":{"type":"integer"}}}`)); err == nil {
		t.Fatal("want an error when a document name is added twice")
	}
	wantResult(t, set.ValidateAt("dup.json#/$defs/x", mustVal(t, `3`)), "type")
	wantResult(t, set.ValidateAt("dup.json#/$defs/x", mustVal(t, `"three"`)), "")
}
