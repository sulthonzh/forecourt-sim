// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"strings"
	"testing"
)

// boundsDocNames are the bounds the policy must name: the eight
// pre-existing bounds and the ones wave 5 lands. The doc is the spec
// (docs/bounds.md): a bound missing from it is a bound the
// integrator cannot discover. The guard checks name coverage only:
// the shipped values are pinned by each owning package's table test,
// not here.
var boundsDocNames = []string{
	// the pre-existing bounds
	"controlReadTimeout",
	"WriteTimeout",
	"maxFrame",
	"MaxConns",
	"muteQueueCap",
	"maxLineLength",
	"maxRequestBuffer",
	"control-rate-limit",
	// the wave-5 bounds
	"ReadIdleTimeout",
	"maxLineBytes",
	"maxReceiptLines",
	"maxReceipts",
	"maxTranscriptBytes",
	"maxLedgerBytes",
}

// boundsDocAnchors are the enforcement anchors the already-true rows
// must cite: the bound name and the file that enforces it.
var boundsDocAnchors = [][2]string{
	{"controlReadTimeout", "internal/app/app.go"},
	{"WriteTimeout", "internal/server/server.go"},
	{"maxFrame", "internal/server/server.go"},
	{"MaxConns", "internal/server/server.go"},
	{"muteQueueCap", "internal/fcc/fcc.go"},
	{"maxLineLength", "internal/fsc/fsc.go"},
	{"maxRequestBuffer", "internal/atg/atg.go"},
	{"control-rate-limit", "internal/control/control.go"},
}

// TestBoundsDocNamesEveryBound: docs/bounds.md names every bound,
// and the already-true rows cite their enforcement file.
func TestBoundsDocNamesEveryBound(t *testing.T) {
	doc := readRepoFile(t, "docs/bounds.md")
	var missing []string
	for _, name := range boundsDocNames {
		if !strings.Contains(doc, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("docs/bounds.md must name every bound; missing: %s", strings.Join(missing, ", "))
	}
	for _, pair := range boundsDocAnchors {
		if !strings.Contains(doc, pair[0]) || !strings.Contains(doc, pair[1]) {
			t.Fatalf("docs/bounds.md must cite the enforcement anchor %s in %s", pair[0], pair[1])
		}
	}
}
