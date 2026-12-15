// SPDX-License-Identifier: Apache-2.0
// genmatrix generates docs/faithfulness-matrix.md from the profiles
// catalogue. CI fails when the committed file drifts.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sulthonzh/forecourt-sim/internal/profiles"
)

func main() {
	dir := flag.String("dir", "profiles", "profiles directory")
	out := flag.String("out", "", "output file (empty prints to stdout)")
	flag.Parse()
	all, err := profiles.LoadDir(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	matrix := profiles.Matrix(all)
	if *out == "" {
		fmt.Print(matrix)
		return
	}
	if err := os.WriteFile(*out, []byte(matrix), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
