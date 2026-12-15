// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wireCodes are the eight frozen error codes: contracts/v1/common.json
// $defs/errorCode, frozen in wave 2a. Production code references the
// constants in internal/contract/codes.go; a production string literal
// re-introduces the typo risk the constants close (one wrong byte
// compiles, and only a negative e2e case that happens to pin that
// exact code would catch it).
var wireCodes = []string{
	"bad_request",
	"not_found",
	"unknown_type",
	"unsupported_version",
	"internal_error",
	"rate_limited",
	"stock_shortage",
	"tank_capacity",
}

// TestProductionCodeLiteralsGone walks internal/'s production Go
// files and fails on any file still carrying one of the eight wire
// codes as a string literal. internal/contract/codes.go (the
// constants themselves) and every _test.go file are exempt: the tests
// pin the wire bytes, and codes.go is the one place the literals live.
func TestProductionCodeLiteralsGone(t *testing.T) {
	root := filepath.Join(repoRoot(t), "internal")
	var hits []string
	fsys := os.DirFS(root)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		// fs.WalkDir paths are always forward-slash: the literal
		// matches without a platform join (cleaner if Windows runs
		// ever come into scope, #277 item 5)
		if p == "contract/codes.go" {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		for _, code := range wireCodes {
			if strings.Contains(string(b), `"`+code+`"`) {
				hits = append(hits, p+": "+code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("production files must use the contract code constants, not literals:\n%s", strings.Join(hits, "\n"))
	}
}
