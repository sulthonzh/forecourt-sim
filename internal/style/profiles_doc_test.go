// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/profiles"
)

// profilesDocMustCarry are the sections and load-bearing phrases
// docs/profiles.md must carry: the three conventions (what the
// faithfulness levels mean on registry and commercial facts, the
// mirror-hosting policy, the transport parameter keys) and the
// phrases they exist for.
var profilesDocMustCarry = []string{
	"## Registry and commercial facts",
	"## Sources and mirrors",
	"## Transport parameter keys",
	"no unauthorized mirror",
	"`listening_port`",
	"`udp_port`",
	"`tcp_port`",
}

// TestProfilesDocNamesTheConventions: docs/profiles.md carries the
// three conventions and the phrases they exist for.
func TestProfilesDocNamesTheConventions(t *testing.T) {
	doc := readRepoFile(t, "docs/profiles.md")
	for _, want := range profilesDocMustCarry {
		if !strings.Contains(doc, want) {
			t.Fatalf("docs/profiles.md must carry %q", want)
		}
	}
}

// TestProfilesDocByteFaithfulListMatchesTheCorpus: the profile
// format doc's byte-faithful bullet enumerates exactly the profiles
// that carry a byte-faithful claim, each id in its own parentheses.
// A profile gaining or losing its byte-faithful claim must update
// the doc in the same change or this fails.
func TestProfilesDocByteFaithfulListMatchesTheCorpus(t *testing.T) {
	all, err := profiles.LoadDir(filepath.Join(repoRoot(t), "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, p := range all {
		for _, c := range p.Claims {
			if c.Faithfulness == "byte-faithful" {
				want = append(want, p.ID)
				break
			}
		}
	}
	if len(want) == 0 {
		t.Fatal("the corpus carries no byte-faithful claim; nothing to pin")
	}
	sort.Strings(want)
	doc := readRepoFile(t, "docs/profiles.md")
	bullet := regexp.MustCompile(`(?m)^- ` + "`byte-faithful`" + `:.*(?:\n  .*)*`).FindString(doc)
	if bullet == "" {
		t.Fatal("docs/profiles.md has no byte-faithful bullet")
	}
	var got []string
	for _, g := range regexp.MustCompile(`\(([^)]+)\)`).FindAllStringSubmatch(bullet, -1) {
		got = append(got, strings.TrimSpace(g[1]))
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("docs/profiles.md's byte-faithful list is %v; the corpus's byte-faithful profiles are %v", got, want)
	}
}
