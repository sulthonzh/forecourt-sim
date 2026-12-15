// SPDX-License-Identifier: Apache-2.0
package contract_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The wave-2a vocabulary pins. Three sources must agree per surface
// and these tests make the agreement mechanical:
//
//   - the request vocabulary: every request.<name> string literal in
//     the surface's dispatch function (fcc dispatch for controller,
//     app dispatchDispenser and dispatchPayment for dispenser and
//     payment),
//   - the event vocabulary: every event.<name> string literal in the
//     surface's emitter files (fcc.go plus fp.go for controller,
//     dispenser.go alone for dispenser, payment.go alone for
//     payment),
//   - the contracts/v1 enums: <surface>.json requestTypes and
//     eventTypes.
//
// Every spoken literal must also have a contract.Dispatch entry, so
// the data-schema router stays pinned to the same vocabulary
// (mutation M3 drops a Dispatch row and must fail here).
//
// Two scan shapes are load-bearing. The request scan walks the whole
// dispatch function body, not just its switch: dispatchDispenser
// handles request.set_price before its switch (the price targets the
// station, not a fuelling point), and only a whole-body walk sees
// it. The event scans walk whole files: dispenser.go's TakeEvents
// forward filter names event.transaction and event.alarm in a case
// clause, and they ride the dispenser wire exactly like its own
// dispenser_state and device_status emits; step 5 froze the
// resulting four-member dispenser enum.

// literalCollector builds an ast.Inspect callback that gathers every
// string literal with the prefix; list hands them back sorted and
// deduped. The callback returns true everywhere (walk the whole
// tree): ast.Inspect requires a func(ast.Node) bool.
func literalCollector(prefix string) (collect func(ast.Node) bool, list func() []string) {
	var got []string
	seen := map[string]bool{}
	collect = func(n ast.Node) bool {
		bl, ok := n.(*ast.BasicLit)
		if !ok || bl.Kind != token.STRING {
			return true
		}
		s, err := strconv.Unquote(bl.Value)
		if err != nil || !strings.HasPrefix(s, prefix) {
			return true
		}
		if len(s) == len(prefix) {
			// a bare prefix literal ("event." inside app.go's
			// prefix checks) is a sentinel, not a spoken type
			return true
		}
		if !seen[s] {
			seen[s] = true
			got = append(got, s)
		}
		return true
	}
	list = func() []string {
		sort.Strings(got)
		return got
	}
	return collect, list
}

// parseOneFile parses one repo source file; a missing file or a
// parse failure fails the test.
func parseOneFile(t *testing.T, root, relFile string) *ast.File {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relFile))
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// funcLiterals returns the prefixed string literals inside one named
// function's body, sorted and deduped.
func funcLiterals(t *testing.T, root, relFile, funcName, prefix string) []string {
	t.Helper()
	f := parseOneFile(t, root, relFile)
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == funcName {
			fn = fd
			break
		}
	}
	if fn == nil || fn.Body == nil {
		t.Fatalf("%s: function %s not found", relFile, funcName)
	}
	collect, list := literalCollector(prefix)
	ast.Inspect(fn.Body, collect)
	return list()
}

// fileLiterals returns the prefixed string literals across the given
// files, sorted and deduped.
func fileLiterals(t *testing.T, root string, relFiles []string, prefix string) []string {
	t.Helper()
	collect, list := literalCollector(prefix)
	for _, rel := range relFiles {
		ast.Inspect(parseOneFile(t, root, rel), collect)
	}
	return list()
}

// schemaEnum reads one closed enum def (requestTypes, eventTypes,
// errorCode) from a contracts/v1 schema file.
func schemaEnum(t *testing.T, schemaFile, defName string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "contracts", "v1", schemaFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	def, ok := doc.Defs[defName]
	if !ok {
		t.Fatalf("%s: no $defs entry %s", schemaFile, defName)
	}
	return def.Enum
}

func strSliceHas(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// compareSets asserts set equality in both directions, with the
// sorted members in the failure messages.
func compareSets(t *testing.T, what string, spoken, enum []string) {
	t.Helper()
	sort.Strings(spoken)
	sort.Strings(enum)
	for _, s := range spoken {
		if !strSliceHas(enum, s) {
			t.Errorf("%s: %q is spoken in source but missing from the schema enum", what, s)
		}
	}
	for _, e := range enum {
		if !strSliceHas(spoken, e) {
			t.Errorf("%s: %q is in the schema enum but no source literal speaks it", what, e)
		}
	}
}

// surfaceOf maps a message example file to the surface schema that
// owns it: the schema file, the per-surface envelope def, and the
// requestTypes members as a set. An unmapped -messages.json file
// fails the test: every example file must name its surface.
func surfaceOf(t *testing.T, name string) (schemaFile, envDef string, reqTypes map[string]bool) {
	switch name {
	case "controller-messages.json":
		schemaFile, envDef = "controller.json", "controllerEnvelope"
	case "dispenser-messages.json":
		schemaFile, envDef = "dispenser.json", "dispenserEnvelope"
	case "payment-messages.json":
		schemaFile, envDef = "payment.json", "paymentEnvelope"
	default:
		t.Fatalf("%s: no surface schema maps this example file", name)
	}
	reqTypes = map[string]bool{}
	for _, tp := range schemaEnum(t, schemaFile, "requestTypes") {
		reqTypes[tp] = true
	}
	return schemaFile, envDef, reqTypes
}

// TestRequestVocabularyMatchesSchemas: every request type a surface's
// dispatch function speaks is a member of that surface's requestTypes
// enum, every enum member is spoken, and every spoken literal has a
// contract.Dispatch entry.
func TestRequestVocabularyMatchesSchemas(t *testing.T) {
	root := repoRoot(t)
	for _, tc := range []struct {
		surface  string
		file     string
		funcName string
	}{
		{"controller", "internal/fcc/fcc.go", "dispatch"},
		{"dispenser", "internal/app/app.go", "dispatchDispenser"},
		{"payment", "internal/app/app.go", "dispatchPayment"},
	} {
		spoken := funcLiterals(t, root, tc.file, tc.funcName, "request.")
		enum := schemaEnum(t, tc.surface+".json", "requestTypes")
		compareSets(t, tc.surface+" requests", spoken, enum)
		for _, tp := range spoken {
			if _, ok := contract.Dispatch[tp]; !ok {
				t.Errorf("%s: spoken literal %s has no contract.Dispatch entry", tc.surface, tp)
			}
		}
	}
}

// TestEventVocabularyMatchesSchemas: every event type a surface's
// emitter files speak is a member of that surface's eventTypes enum,
// every enum member is spoken, and every spoken literal has a
// contract.Dispatch entry.
func TestEventVocabularyMatchesSchemas(t *testing.T) {
	root := repoRoot(t)
	for _, tc := range []struct {
		surface string
		files   []string
	}{
		{"controller", []string{"internal/fcc/fcc.go", "internal/fp/fp.go", "internal/app/app.go"}},
		{"dispenser", []string{"internal/dispenser/dispenser.go", "internal/app/app.go"}},
		{"payment", []string{"internal/payment/payment.go"}},
	} {
		spoken := fileLiterals(t, root, tc.files, "event.")
		enum := schemaEnum(t, tc.surface+".json", "eventTypes")
		compareSets(t, tc.surface+" events", spoken, enum)
		for _, tp := range spoken {
			if _, ok := contract.Dispatch[tp]; !ok {
				t.Errorf("%s: spoken literal %s has no contract.Dispatch entry", tc.surface, tp)
			}
		}
	}
}

// envelopeTypeEnum reads the per-surface envelope's closed type enum
// ($defs.<surface>Envelope.properties.type.enum). schemaEnum above
// only reads top-level def enums, and the envelope enum is nested one
// level down.
func envelopeTypeEnum(t *testing.T, schemaFile, envDef string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "contracts", "v1", schemaFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]struct {
			Properties struct {
				Type struct {
					Enum []string `json:"enum"`
				} `json:"type"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	env, ok := doc.Defs[envDef]
	if !ok {
		t.Fatalf("%s: no $defs entry %s", schemaFile, envDef)
	}
	if len(env.Properties.Type.Enum) == 0 {
		t.Fatalf("%s: %s carries no properties.type.enum", schemaFile, envDef)
	}
	return env.Properties.Type.Enum
}

// TestEnvelopeTypeEnumEqualsVocabularyUnion: each per-surface
// envelope's closed type.enum equals that surface's requestTypes plus
// eventTypes plus "response" (wave-2a residual: the envelope enum is
// a hand-maintained copy of the union and drifts silently when a type
// is added to one side only).
func TestEnvelopeTypeEnumEqualsVocabularyUnion(t *testing.T) {
	for _, surface := range []string{"controller", "dispenser", "payment"} {
		schemaFile := surface + ".json"
		union := schemaEnum(t, schemaFile, "requestTypes")
		union = append(union, schemaEnum(t, schemaFile, "eventTypes")...)
		union = append(union, "response")
		got := envelopeTypeEnum(t, schemaFile, surface+"Envelope")
		compareSets(t, surface+" envelope type enum", got, union)
	}
}

// TestDuplicateIdContractDocumented pins the duplicate-id statement in
// all three surface docs (wave 2b): duplicate request ids are
// idempotent, the stored original response is re-sent verbatim, and a
// wrong-version request answers unsupported_version even when its id
// is stored. Line breaks are normalized before the match: the docs
// wrap, the statement does not depend on the wrap.
func TestDuplicateIdContractDocumented(t *testing.T) {
	want := []string{
		"duplicate request ids are idempotent: the stored original response is re-sent verbatim",
		"a request whose contract version is not 1 answers error code unsupported_version even when its id is stored",
	}
	for _, doc := range []string{"controller.md", "dispenser.md", "payment.md"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "contract", doc))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ToLower(strings.Join(strings.Fields(string(raw)), " "))
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Fatalf("docs/contract/%s: missing the duplicate-id statement %q", doc, w)
			}
		}
	}
}
