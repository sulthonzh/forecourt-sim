// Package style holds repository guard tests: the no-outbound-dial rule
// and the forbidden character scan. It has no runtime code.
package style_test

import (
	"fmt"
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
// or section sign in any source, doc or config file. A hit in LICENSE
// means a wrong licence text was fetched.
func TestForbiddenRunes(t *testing.T) {
	root := repoRoot(t)
	skipDirs := map[string]bool{".git": true, "bin": true, "node_modules": true, "dist": true}
	exts := map[string]bool{
		".go": true, ".md": true, ".json": true, ".yaml": true, ".yml": true,
		".mjs": true, ".py": true, ".ts": true, ".sh": true,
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
		if !exts[filepath.Ext(p)] && filepath.Base(p) != "LICENSE" {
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
