// SPDX-License-Identifier: Apache-2.0
// Package style holds repository guard tests: the no-outbound-dial rule
// and the forbidden character scan. It has no runtime code.
package style_test

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// forbiddenDials are the API entry points that reach outside the
// process: the raw socket dialers, the context dialer and the http
// client shortcuts and constructor.
var forbiddenDials = []string{
	"net.Dial(",
	"net.DialTimeout(",
	"DialContext(",
	"http.Get(",
	"http.Post(",
	"http.Client{",
	"http.PostForm(",
	"http.Head(",
	"new(http.Client",
	"http.DefaultClient",
}

// scanForDials walks root (a repository checkout) and returns the
// relative paths of the non-test Go files that contain a forbidden
// dial, each as "path: pattern". internal/recording/proxy.go is the
// only permitted outbound path (it is operator driven via --target);
// test files are excluded because they exercise the loopback
// listeners.
func scanForDials(root string) ([]string, error) {
	allow := filepath.Join("internal", "recording", "proxy.go")
	var hits []string
	for _, r := range []string{filepath.Join(root, "internal"), filepath.Join(root, "cmd")} {
		err := filepath.WalkDir(r, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			if rel == allow {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, call := range forbiddenDials {
				if strings.Contains(string(src), call) {
					hits = append(hits, rel+": "+call)
				}
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return hits, err
		}
	}
	return hits, nil
}

// TestNoOutboundDial asserts that no non-test Go file under internal/
// or cmd/ dials out. The recorder proxy is the only permitted outbound
// path (it is operator driven via --target); test files are excluded
// because they exercise the loopback listeners.
func TestNoOutboundDial(t *testing.T) {
	hits, err := scanForDials(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		t.Errorf("%s: outbound dial is forbidden (only internal/recording/proxy.go may dial)", h)
	}
}

// TestNoOutboundDialPatterns pins the pattern list on a scratch tree:
// every pattern the guard must cover trips it in a non-test Go file,
// and the recording proxy stays exempt with all of them at once. The
// required list is pinned here, independently of the guard's list.
func TestNoOutboundDialPatterns(t *testing.T) {
	required := []string{
		"net.Dial(",
		"net.DialTimeout(",
		"DialContext(",
		"http.Get(",
		"http.Post(",
		"http.Client{",
		"http.PostForm(",
		"http.Head(",
		"new(http.Client",
		"http.DefaultClient",
	}
	root := t.TempDir()
	for _, d := range [][]string{
		{"internal", "recording"},
		{"internal", "device"},
		{"cmd", "scratch"},
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Join(d...)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// the documented exception: every pattern, allowed in this one file
	proxy := "package recording\n"
	for _, p := range required {
		proxy += "// " + p + "\n"
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "recording", "proxy.go"), []byte(proxy), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, p := range required {
		dir := filepath.Join(root, "internal", "device")
		if i%2 == 1 {
			dir = filepath.Join(root, "cmd", "scratch")
		}
		name := fmt.Sprintf("scratch%d.go", i)
		body := "package scratch\n\n// outbound: " + p + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := scanForDials(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range required {
		found := false
		for _, h := range hits {
			if strings.HasSuffix(h, ": "+p) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the guard must trip on %q in a non-test go file; hits were %v", p, hits)
		}
	}
	if len(hits) != len(required) {
		t.Errorf("want exactly one hit per pattern (%d), got %d: %v", len(required), len(hits), hits)
	}
}

// TestForbiddenRunes walks the repository and fails on em dash, en dash
// or section sign in any source, doc or config file, including the
// extensionless ones (Makefile, Dockerfile, NOTICE, dotfiles, go.mod).
// A hit in LICENSE means a wrong licence text was fetched.
func TestForbiddenRunes(t *testing.T) {
	root := repoRoot(t)
	skipDirs := map[string]bool{".git": true, "bin": true, "node_modules": true, "dist": true}
	exts := map[string]bool{
		".go": true, ".md": true, ".json": true, ".yaml": true, ".yml": true,
		".mjs": true, ".py": true, ".ts": true, ".sh": true,
	}
	extless := map[string]bool{
		"Makefile": true, "Dockerfile": true, "NOTICE": true,
		".gitignore": true, ".dockerignore": true, "go.mod": true,
	}
	bad := map[rune]string{'\u2014': "em dash", '\u2013': "en dash", '\u00A7': "section sign"}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !exts[filepath.Ext(p)] && !extless[filepath.Base(p)] && filepath.Base(p) != "LICENSE" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		text := string(data)
		for _, r := range text {
			if name, hit := bad[r]; hit {
				t.Errorf("%s: forbidden %s rune (U+%04X)", rel, name, r)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// scanDeviceImports walks the device, codec and machine packages'
// non-test files (server, fcc, fsc, atg, dispenser, payment,
// printer, fp) and returns their internal imports outside the
// allowlist, each as "pkg/file.go: import". The device surfaces may
// depend only on the message contract, the clock, the core, the
// fuelling-point machines and the shared NDJSON server: nothing
// reaches the control plane, the app, the metrics or the oplog, so
// no device surface can grow a control-plane route.
func scanDeviceImports(root string) ([]string, error) {
	allowed := map[string]bool{
		"contract": true, "clock": true, "core": true, "fp": true, "server": true,
	}
	const mod = "github.com/sulthonzh/forecourt-sim/internal/"
	var hits []string
	for _, pkg := range []string{"server", "fcc", "fsc", "fp", "atg", "dispenser", "payment", "printer"} {
		dir := filepath.Join(root, "internal", pkg)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return hits, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			src, err := os.ReadFile(path)
			if err != nil {
				return hits, err
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, src, parser.ImportsOnly)
			if err != nil {
				return hits, err
			}
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if !strings.HasPrefix(p, mod) {
					continue
				}
				if !allowed[strings.TrimPrefix(p, mod)] {
					hits = append(hits, pkg+"/"+e.Name()+": "+p)
				}
			}
		}
	}
	return hits, nil
}

// TestDevicePackageImports: the server, fcc, fsc, atg, dispenser,
// payment, printer and fp packages import only std and
// internal/{contract, clock, core, fp, server}.
func TestDevicePackageImports(t *testing.T) {
	hits, err := scanDeviceImports(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		t.Errorf("%s: device and codec packages may import only std and internal/{contract,clock,core,fp,server}", h)
	}
}

// TestDeviceImportGuardTrips pins the guard on a scratch tree: a
// planted import of the app or the control plane trips it in fcc,
// fsc and fp, an allowed import does not.
func TestDeviceImportGuardTrips(t *testing.T) {
	root := t.TempDir()
	for _, pkg := range []string{"server", "fcc", "fsc", "fp", "atg", "dispenser", "payment", "printer"} {
		if err := os.MkdirAll(filepath.Join(root, "internal", pkg), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(pkg, name, imp string) {
		body := "package " + pkg + "\n\nimport \"" + imp + "\"\n"
		if err := os.WriteFile(filepath.Join(root, "internal", pkg, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("fcc", "bad.go", "github.com/sulthonzh/forecourt-sim/internal/app")
	write("fcc", "good.go", "github.com/sulthonzh/forecourt-sim/internal/server")
	write("payment", "bad2.go", "github.com/sulthonzh/forecourt-sim/internal/control")
	write("fsc", "bad3.go", "github.com/sulthonzh/forecourt-sim/internal/app")
	write("fp", "bad4.go", "github.com/sulthonzh/forecourt-sim/internal/control")
	hits, err := scanDeviceImports(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 4 {
		t.Fatalf("the guard must trip on all four violating imports, got %v", hits)
	}
	for _, h := range hits {
		if !strings.Contains(h, "bad") {
			t.Fatalf("the guard must name the violating files, got %v", hits)
		}
	}
}
