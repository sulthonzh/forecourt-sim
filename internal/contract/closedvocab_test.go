// SPDX-License-Identifier: Apache-2.0

package contract_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The closed-object policy (SD-x1): every object schema under the
// contracts/v1 $defs rejects unknown properties. The ratified
// passthroughs are enumerated here; an open object schema whose path
// is not allowlisted fails, and an allowlist entry that no longer
// names an open schema fails too, so the policy can only change
// through a deliberate edit of this file.
//
// Why the passthroughs exist: an envelope's data is the discriminated
// union carrier typed by the per-type $defs, responseData.result is
// typed per request type the same way, and a transcript record's msg
// carries whole envelopes verbatim (recording is a byte-level log,
// not a re-typed view).
//
// The walker traverses the full schema graph, not just properties and
// items: compositional members (anyOf/oneOf/allOf) and $ref targets
// are walked too (#265), so an open object introduced through any
// edge of the graph must still be allowlisted here.
func TestClosedObjectPolicy(t *testing.T) {
	dir := filepath.Join(repoRoot(t), "contracts", "v1")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	// load every document first: $ref edges can point across files
	docs := map[string]map[string]map[string]any{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Defs map[string]map[string]any `json:"$defs"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("decode %s: %v", e.Name(), err)
		}
		docs[e.Name()] = doc.Defs
	}
	allow := map[string]bool{
		"common.json:requestEnvelope.data":        true,
		"common.json:eventEnvelope.data":          true,
		"common.json:responseEnvelope.data":       true,
		"common.json:responseData.result":         true,
		"controller.json:controllerEnvelope.data": true,
		"dispenser.json:dispenserEnvelope.data":   true,
		"payment.json:paymentEnvelope.data":       true,
		"recorder.json:transcriptRecord.msg":      true,
	}
	w := &walker{
		t: t, allow: allow, used: map[string]bool{},
		walked: map[string]bool{}, docs: docs,
	}
	files := make([]string, 0, len(docs))
	for name := range docs {
		files = append(files, name)
	}
	sort.Strings(files)
	for _, file := range files {
		names := make([]string, 0, len(docs[file]))
		for name := range docs[file] {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			w.walkDef(file, name)
		}
	}
	for path := range allow {
		if !w.used[path] {
			w.problems = append(w.problems, "stale allowlist entry "+path+
				" names no open object schema")
		}
	}
	sort.Strings(w.problems)
	if len(w.problems) > 0 {
		t.Fatalf("the closed-object policy is violated:\n  %s",
			strings.Join(w.problems, "\n  "))
	}
}

// walker carries the closed-object policy state across the corpus:
// the allowlist and the used set, the defs already walked (cycle
// safety for $ref edges), the loaded documents (for cross-file
// refs) and the accumulating problem list.
type walker struct {
	t        *testing.T
	allow    map[string]bool
	used     map[string]bool
	walked   map[string]bool
	docs     map[string]map[string]map[string]any
	problems []string
}

// walkDef walks one named $def exactly once: a $ref chain that loops
// terminates at the walked mark, and a def reached through a ref
// gets the same walk (and the same path name) as one reached from
// the top-level loop.
func (w *walker) walkDef(file, name string) {
	if w.walked[file+"\x00"+name] {
		return
	}
	w.walked[file+"\x00"+name] = true
	defs, ok := w.docs[file]
	if !ok {
		w.t.Fatalf("walkDef: no document %q in the corpus", file)
	}
	node, ok := defs[name]
	if !ok {
		w.t.Fatalf("walkDef: no $def %q in %q (a dangling $ref?)", name, file)
	}
	w.walkObject(file, file+":"+name, node)
}

// resolveRef maps the two $ref forms the corpus uses to a target
// def: "#/$defs/name" (same file) and "file.json#/$defs/name"
// (another document). Any other form is a deliberate-change stop:
// the corpus is verified free of other forms, so meeting one means
// the contract vocabulary changed and this walker must be extended
// first.
func (w *walker) resolveRef(file, ref string) (string, string) {
	if strings.HasPrefix(ref, "#/$defs/") {
		return file, strings.TrimPrefix(ref, "#/$defs/")
	}
	if i := strings.Index(ref, "#/$defs/"); i > 0 && strings.HasSuffix(ref[:i], ".json") {
		target := ref[:i]
		if _, ok := w.docs[target]; !ok {
			w.t.Fatalf("$ref %q in %s names no document in the corpus", ref, file)
		}
		return target, strings.TrimPrefix(ref[i:], "#/$defs/")
	}
	w.t.Fatalf("unhandled $ref form %q in %s: the corpus was verified free of other forms at wave 6b; a new form is a deliberate change that must extend the walker", ref, file)
	return "", ""
}

// walkObject checks every object-schema node under a $def: the def
// itself and, recursively, its properties, array items,
// compositional members (anyOf/oneOf/allOf) and $ref targets. An
// object schema without additionalProperties:false must be
// allowlisted.
func (w *walker) walkObject(file, path string, node map[string]any) {
	if typ, ok := node["type"].(string); ok && typ == "object" {
		ap, hasAP := node["additionalProperties"].(bool)
		isClosed := hasAP && !ap
		if !isClosed {
			if w.allow[path] {
				w.used[path] = true
			} else {
				w.problems = append(w.problems, "open object schema "+path+
					" is not allowlisted")
			}
		}
	}
	if ref, ok := node["$ref"].(string); ok {
		targetFile, name := w.resolveRef(file, ref)
		w.walkDef(targetFile, name)
	}
	if props, ok := node["properties"].(map[string]any); ok {
		names := make([]string, 0, len(props))
		for name := range props {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			sub, ok := props[name].(map[string]any)
			if !ok {
				w.t.Fatalf("%s.%s is not a schema object", path, name)
			}
			w.walkObject(file, path+"."+name, sub)
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		w.walkObject(file, path+".items", items)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		arr, ok := node[key].([]any)
		if !ok {
			continue
		}
		for i, member := range arr {
			sub, ok := member.(map[string]any)
			if !ok {
				w.t.Fatalf("%s.%s[%d] is not a schema object", path, key, i)
			}
			w.walkObject(file, fmt.Sprintf("%s.%s[%d]", path, key, i), sub)
		}
	}
}

// TestWalkObjectCoversCompositionalEdges: the walker traverses
// anyOf/oneOf/allOf members and both $ref forms, so an open object
// introduced through a compositional edge cannot ship silently
// (#265: the corpus is free of these keywords today; the walker no
// longer assumes it stays that way).
func TestWalkObjectCoversCompositionalEdges(t *testing.T) {
	docs := map[string]map[string]map[string]any{
		"a.json": {
			"closed": {"type": "object", "additionalProperties": false},
			"open":   {"type": "object"},
		},
		"b.json": {
			"openToo": {"type": "object"},
		},
	}
	cases := []struct {
		name string
		root map[string]any
		want string
	}{
		{"anyOf member", map[string]any{
			"anyOf": []any{
				map[string]any{"$ref": "#/$defs/closed"},
				map[string]any{"$ref": "#/$defs/open"},
			},
		}, "open object schema a.json:open is not allowlisted"},
		{"oneOf member", map[string]any{
			"oneOf": []any{
				map[string]any{"$ref": "#/$defs/closed"},
				map[string]any{"$ref": "#/$defs/open"},
			},
		}, "open object schema a.json:open is not allowlisted"},
		{"allOf member", map[string]any{
			"allOf": []any{
				map[string]any{"$ref": "#/$defs/closed"},
				map[string]any{"type": "object"},
			},
		}, "open object schema a.json:root.allOf[1] is not allowlisted"},
		{"external ref", map[string]any{
			"$ref": "b.json#/$defs/openToo",
		}, "open object schema b.json:openToo is not allowlisted"},
	}
	for _, tc := range cases {
		docs["a.json"]["root"] = tc.root
		w := &walker{
			t: t, allow: map[string]bool{}, used: map[string]bool{},
			walked: map[string]bool{}, docs: docs,
		}
		w.walkDef("a.json", "root")
		found := false
		for _, p := range w.problems {
			if p == tc.want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: the walker must reach the open object, want %q, got %v", tc.name, tc.want, w.problems)
		}
	}
	// the negative: every edge to a closed target finds nothing
	docs["a.json"]["root"] = map[string]any{
		"anyOf": []any{map[string]any{"$ref": "#/$defs/closed"}},
	}
	w := &walker{
		t: t, allow: map[string]bool{}, used: map[string]bool{},
		walked: map[string]bool{}, docs: docs,
	}
	w.walkDef("a.json", "root")
	if len(w.problems) != 0 {
		t.Fatalf("a fully closed compositional schema must find nothing, got %v", w.problems)
	}
}
