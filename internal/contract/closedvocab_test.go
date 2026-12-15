// SPDX-License-Identifier: Apache-2.0
package contract_test

import (
	"encoding/json"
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
func TestClosedObjectPolicy(t *testing.T) {
	dir := filepath.Join(repoRoot(t), "contracts", "v1")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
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
	used := map[string]bool{}
	var problems []string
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
		names := make([]string, 0, len(doc.Defs))
		for name := range doc.Defs {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			walkObject(t, e.Name()+":"+name, doc.Defs[name], allow, used,
				&problems)
		}
	}
	for path := range allow {
		if !used[path] {
			problems = append(problems, "stale allowlist entry "+path+
				" names no open object schema")
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("the closed-object policy is violated:\n  %s",
			strings.Join(problems, "\n  "))
	}
}

// walkObject checks every object-schema node under a $def: the def
// itself and, recursively, its properties and array items. An object
// schema without additionalProperties:false must be allowlisted.
func walkObject(t *testing.T, path string, node map[string]any,
	allow, used map[string]bool, problems *[]string) {
	if typ, ok := node["type"].(string); ok && typ == "object" {
		ap, hasAP := node["additionalProperties"].(bool)
		isClosed := hasAP && !ap
		if !isClosed {
			if allow[path] {
				used[path] = true
			} else {
				*problems = append(*problems, "open object schema "+path+
					" is not allowlisted")
			}
		}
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
				t.Fatalf("%s.%s is not a schema object", path, name)
			}
			walkObject(t, path+"."+name, sub, allow, used, problems)
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		walkObject(t, path+".items", items, allow, used, problems)
	}
}
