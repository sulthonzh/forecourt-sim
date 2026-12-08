// Package style holds repository guard tests: the no-outbound-dial rule
// and the forbidden character scan. It has no runtime code.
package style_test

import (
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

// TestNoOutboundDial asserts that no non-test Go file under internal/ or
// cmd/ dials out. The recorder proxy is the only permitted outbound path
// (it is operator driven via --target); test files are excluded because
// they exercise the loopback listeners.
func TestNoOutboundDial(t *testing.T) {
	root := repoRoot(t)
	allow := filepath.Join("internal", "recording", "proxy.go")
	roots := []string{filepath.Join(root, "internal"), filepath.Join(root, "cmd")}
	for _, r := range roots {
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
			for _, call := range []string{"net.Dial(", "net.DialTimeout("} {
				if strings.Contains(string(src), call) {
					t.Errorf("%s: outbound dial %s is forbidden (only internal/recording/proxy.go may dial)", rel, call)
				}
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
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
