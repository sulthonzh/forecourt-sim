// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoticeMatchesProfiles holds the NOTICE vendor catalogue to
// the profiles directory (audit round 3, finding 8: the
// faithfulness matrix is CI-gated but NOTICE was hand-maintained,
// so a new profile could drift the vendor list silently).
func TestNoticeMatchesProfiles(t *testing.T) {
	root := repoRoot(t)
	entries, err := os.ReadDir(filepath.Join(root, "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	fromProfiles := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "profiles", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var p struct {
			Vendor string `json:"vendor"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		if p.Vendor == "" {
			t.Fatalf("%s: no vendor field", e.Name())
		}
		fromProfiles[p.Vendor] = true
	}

	notice := readRepoFile(t, "NOTICE")
	open := strings.Index(notice, "Vendor names (")
	// the closing phrase wraps mid-way in NOTICE (") appear only
	// to" ends a line, "describe" starts the next), so the closer
	// is the phrase up to the line break
	closer := strings.Index(notice, ") appear only to")
	if open < 0 || closer < 0 || closer < open {
		t.Fatal("the NOTICE vendor list was not found")
	}
	inner := notice[open+len("Vendor names (") : closer]
	// the list wraps lines mid-name (Wenzhou Blue Sky and Dover
	// Fueling Solutions each break across a newline, and some
	// commas are followed by a line break with no space), so
	// collapse all whitespace first; then the final two names
	// are joined by " and "; no vendor name contains a comma
	// or the word " and "
	inner = strings.Join(strings.Fields(inner), " ")
	for _, name := range strings.Split(strings.ReplaceAll(inner, " and ", ", "), ", ") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !fromProfiles[name] {
			t.Fatalf("NOTICE lists %q, which no profile declares as its vendor", name)
		}
		delete(fromProfiles, name)
	}
	for name := range fromProfiles {
		t.Fatalf("profile vendor %q is missing from the NOTICE catalogue", name)
	}
}

// TestNOTICECarriesLegalTexts: the Apache attribution stanza (issue
// #221), the FSC3000 model-level line (issue #224) and the ESC/POS
// trademark sentence (issue #222) ride the NOTICE file; the
// provenance test pins the TypeScript copy byte-identical, so the
// wave re-syncs it in the same commit.
func TestNOTICECarriesLegalTexts(t *testing.T) {
	notice := readRepoFile(t, "NOTICE")
	for _, want := range []string{
		"Licensed under the Apache License, Version 2.0 (the \"License\")",
		"OPW Petro Vend FSC3000",
		"ESC/POS is a trademark of Seiko Epson Corporation",
	} {
		if !strings.Contains(notice, want) {
			t.Fatalf("NOTICE must carry %q", want)
		}
	}
}
