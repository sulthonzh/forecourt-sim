// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"strings"
	"testing"
)

// guideMustCarry are the strings docs/profiles-guide.md must carry:
// the seven class names, the vendor-twin note, the corrected corpus
// count, and the load-bearing items of the single-citation risk
// list, each of which names its one in-repo home.
var guideMustCarry = []string{
	// the seven classes, the empty integrator included
	"dispenser",
	"controller",
	"tank_gauge",
	"payment_terminal",
	"payment_gateway",
	"printer",
	"integrator",
	// the vendor twins (the corpus's near-duplicate pair)
	"changlong",
	"langfeng",
	"identical transport data",
	// the corrected corpus count
	"51 profiles",
	// the single-citation risk list's load-bearing items
	"packed record layouts",
	"FF1B",
	"six NUL",
	"payload length heuristic",
	"bcfghijn",
	"CRLF",
	"ESC/POS",
	"prompt strings",
}

// TestGuideNamesClassesTwinsAndRisks: the selection guide exists,
// names every class, carries the twin note and the corrected count,
// and names every single-citation risk with its in-repo source.
func TestGuideNamesClassesTwinsAndRisks(t *testing.T) {
	doc := readRepoFile(t, "docs/profiles-guide.md")
	for _, want := range guideMustCarry {
		if !strings.Contains(doc, want) {
			t.Fatalf("docs/profiles-guide.md must carry %q", want)
		}
	}
}

// guideMustNotCarry are the claims the corpus contradicts: the
// guide must not call gilbarco-two-wire the one dispenser link with
// published current loop levels while it also prints wayne-us-cl's
// levels (the wave-6a review follow-up).
var guideMustNotCarry = []string{
	"the one dispenser link",
}

// TestGuideClaimsNoUniquenessTheCorpusContradicts: the guide's
// contract is what actually discriminates the profiles, so a
// uniqueness claim the corpus contradicts is a defect, not a
// discriminator.
func TestGuideClaimsNoUniquenessTheCorpusContradicts(t *testing.T) {
	doc := readRepoFile(t, "docs/profiles-guide.md")
	for _, banned := range guideMustNotCarry {
		if strings.Contains(doc, banned) {
			t.Fatalf("docs/profiles-guide.md must not carry %q: the corpus contradicts it (wayne-us-cl also publishes current loop levels)", banned)
		}
	}
}
