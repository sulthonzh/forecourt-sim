// SPDX-License-Identifier: Apache-2.0

package style_test

import (
	"strings"
	"testing"
)

// TestMetrologyCrossRefs: the measurement-adjacent contract pages
// point at the central disclaimer (issue #223) and the recorder doc
// states the SetMute blind spot (issue #237). The docs wrap lines, so
// the match collapses whitespace first.
func TestMetrologyCrossRefs(t *testing.T) {
	pages := []struct{ rel, want string }{
		{"docs/contract/atg.md",
			"None of these values is a regulated measurement; see the metrology disclaimer in NOTICE."},
		{"docs/contract/control.md",
			"None of these values is a regulated measurement; see the metrology disclaimer in NOTICE."},
		{"docs/contract/recorder.md",
			"Frames queued while the fcc is muted and flushed on unmute are unrecorded, by design"},
	}
	for _, page := range pages {
		flow := strings.Join(strings.Fields(readRepoFile(t, page.rel)), " ")
		if !strings.Contains(flow, strings.Join(strings.Fields(page.want), " ")) {
			t.Fatalf("%s must carry %q", page.rel, page.want)
		}
	}
}
