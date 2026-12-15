// SPDX-License-Identifier: Apache-2.0

package style_test

import (
	"strings"
	"testing"
)

// TestCONTRIBUTINGExists: the contributor surface (issue #211) is a
// links page under 60 lines carrying the three-tier capability
// matrix (issue #218) and the fork-CI rationale pointer (issue #219).
func TestCONTRIBUTINGExists(t *testing.T) {
	doc := readRepoFile(t, "CONTRIBUTING.md")
	for _, want := range []string{
		"Only Go (any machine)",
		"Go plus Node",
		"Docker (any engine",
		"make check",
		"CHECK-OK",
		"ENGINE",
		"fork",
		"Task 16",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("CONTRIBUTING.md must carry %q", want)
		}
	}
}
