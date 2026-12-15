// SPDX-License-Identifier: Apache-2.0

// doccheck is the docs consistency gate (issue #232): it pins the
// integration-only marker inventory across README.md and RUNBOOK.md
// and re-runs the faithfulness-matrix regeneration diff - the two
// machine-checkable doc invariants. Stdlib Go on the genmatrix
// pattern: exit 0 with one OK line, nonzero naming the drift.
//
// The pinned inventory: 18 marker sites cover the audit's 26
// integration-only command rows (probes that share one block share
// its marker; the README quickstart fence is exempt by design - it
// is the front door that starts the station itself). The audit's
// own FL11 count note, stated not reconciled: the report's flags
// section says 10 documented commands, the table flags 12 rows.
package main

import (
	"bytes"
	"fmt"
	"os"

	"github.com/sulthonzh/forecourt-sim/internal/profiles"
)

// marker is the machine-greppable line the marker pass places
// immediately above each integration-only command block.
const marker = "<!-- doccheck: integration-only -->"

// wantMarkers pins the inventory count (the package comment maps
// the 18 sites to the audit's 26 rows).
const wantMarkers = 18

func main() {
	got := 0
	for _, name := range []string{"README.md", "RUNBOOK.md"} {
		b, err := os.ReadFile(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		got += bytes.Count(b, []byte(marker))
	}
	if got != wantMarkers {
		fmt.Fprintf(os.Stderr, "doccheck: integration-only marker count is %d, want %d (the doccommands inventory drifted)\n", got, wantMarkers)
		os.Exit(1)
	}
	all, err := profiles.LoadDir("profiles")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	committed, err := os.ReadFile("docs/faithfulness-matrix.md")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if string(committed) != profiles.Matrix(all) {
		fmt.Fprintln(os.Stderr, "doccheck: docs/faithfulness-matrix.md drifted from the profiles catalogue (regen: make matrix)")
		os.Exit(1)
	}
	fmt.Println("doccheck: OK")
}
