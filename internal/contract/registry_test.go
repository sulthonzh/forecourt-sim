// SPDX-License-Identifier: Apache-2.0
package contract_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// litString reports the string value of an expression that is a
// string literal; a variable (ce.Code) or any other expression is
// not a literal and reports false.
func litString(expr ast.Expr) (string, bool) {
	bl, ok := expr.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

// codeConsts resolves internal/contract's Code* constants to their
// wire values: the constants replaced the construction-site literals,
// and the scan must read through them. Collected from every non-test
// const declaration whose name starts with Code and whose value is a
// string literal (internal/contract/codes.go is the one producer).
var codeConsts = map[string]string{}

// litCode reports the wire value of a code argument: a string
// literal, or an identifier that names a collected Code* constant
// (bare CodeBadRequest or the qualified contract.CodeBadRequest form).
func litCode(expr ast.Expr) (string, bool) {
	if s, ok := litString(expr); ok {
		return s, true
	}
	var name string
	switch e := expr.(type) {
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		name = e.Sel.Name
	}
	if name != "" {
		if v, ok := codeConsts[name]; ok {
			return v, true
		}
	}
	return "", false
}

// collectCodeConsts records every Code* const with a string-literal
// value across the same trees the registry scan walks.
func collectCodeConsts(root string) {
	for _, dir := range []string{"internal", "cmd"} {
		_ = filepath.Walk(filepath.Join(root, dir), func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
			if err != nil {
				return nil
			}
			ast.Inspect(f, func(n ast.Node) bool {
				gd, ok := n.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST {
					return true
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
						continue
					}
					if !strings.HasPrefix(vs.Names[0].Name, "Code") {
						continue
					}
					if s, ok := litString(vs.Values[0]); ok {
						codeConsts[vs.Names[0].Name] = s
					}
				}
				return true
			})
			return nil
		})
	}
}

// litCallee names a call expression's function: bare identifiers and
// selector names alike (s.errorResp, errorBody, control.ErrorBody).
func litCallee(expr ast.Expr) string {
	switch fn := expr.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

// litTypeName names a composite literal's type, bare or selected
// (Error, core.Error, contract.Error all report Error; AlarmData and
// every other struct type report their own name).
func litTypeName(expr ast.Expr) string {
	switch ty := expr.(type) {
	case *ast.Ident:
		return ty.Name
	case *ast.SelectorExpr:
		return ty.Sel.Name
	}
	return ""
}

// TestErrorCodeRegistryMatchesSchema pins the error-code registry
// from source (wave 2a): the set of codes at the production error
// construction sites - as literals or as internal/contract's Code*
// constants, which the scan reads through - equals the common.json
// errorCode enum, both directions. The scan walks every non-test .go file under
// internal/ and cmd/ and collects the code argument of the six
// construction forms:
//
//	errorResp(..., "code", ...) and errorFrame(..., "code", ...)
//	  the code literal is the second argument
//	errorBody("code", ...), ErrorBody("code", ...) and errf("code", ...)
//	  the code literal is the first argument
//	Error{Code: "code", ...}
//	  the Code field of an Error struct literal
//
// Site counts drift as code grows and are deliberately not pinned;
// the SET is the contract. Two notes hold by construction:
// rate_limited is control plane only (its one production site is
// internal/control/control.go:58, the HTTP rate limiter; no TCP
// surface emits it), and the alarm codes tank_low and tank_empty
// (core.go:345, fp.go:510) are AlarmData payloads, not error codes -
// the scan matches only the six forms above, so they never enter the
// set.
func TestErrorCodeRegistryMatchesSchema(t *testing.T) {
	// startup-only codes never cross a wire and stay out of the
	// registry: bad_config is constructed by core.Load while
	// reading the station document (core.go:82-111, seven sites)
	// and surfaces only as a process-startup failure. A new
	// startup-only code must be added here consciously.
	startupOnly := map[string]bool{"bad_config": true}

	enum := schemaEnum(t, "common.json", "errorCode")
	root := repoRoot(t)
	collectCodeConsts(root)
	var codes []string
	seen := map[string]bool{}
	add := func(c string) {
		if startupOnly[c] {
			return
		}
		if !seen[c] {
			seen[c] = true
			codes = append(codes, c)
		}
	}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.Walk(filepath.Join(root, dir), func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch site := n.(type) {
				case *ast.CallExpr:
					idx := -1
					switch litCallee(site.Fun) {
					case "errorResp", "errorFrame":
						idx = 1
					case "errorBody", "ErrorBody", "errf":
						idx = 0
					}
					if idx >= 0 && idx < len(site.Args) {
						if c, ok := litCode(site.Args[idx]); ok {
							add(c)
						}
					}
				case *ast.CompositeLit:
					if litTypeName(site.Type) != "Error" {
						return true
					}
					for _, elt := range site.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Code" {
							if c, ok := litCode(kv.Value); ok {
								add(c)
							}
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	compareSets(t, "error codes", codes, enum)
}
