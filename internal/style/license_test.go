// SPDX-License-Identifier: Apache-2.0

package style_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// spdxComment maps each in-scope source extension to the comment
// prefix its SPDX line carries.
var spdxComment = map[string]string{
	".go": "//", ".ts": "//", ".tsx": "//", ".js": "//", ".mjs": "//", ".py": "#",
}

// TestSPDXHeaders walks the repository the way codes_test.go walks
// internal/ (fs.WalkDir, skipping .git, bin, node_modules and dist)
// and fails naming every source file whose first line is not the
// Apache-2.0 identifier for Go, TypeScript and JavaScript sources
// (`// SPDX-License-Identifier: Apache-2.0`) and Python
// (`# SPDX-License-Identifier: Apache-2.0`), as line 1, or line 2
// when the file opens with a shebang (issue #220, the wave-6b SPDX
// pass).
func TestSPDXHeaders(t *testing.T) {
	root := repoRoot(t)
	skipDirs := map[string]bool{".git": true, "bin": true, "node_modules": true, "dist": true}
	var missing []string
	fsys := os.DirFS(root)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		prefix, ok := spdxComment[filepath.Ext(p)]
		if !ok {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		want := prefix + " SPDX-License-Identifier: Apache-2.0"
		lines := strings.Split(string(b), "\n")
		first := 0
		if strings.HasPrefix(lines[0], "#!") {
			first = 1
		}
		if first >= len(lines) || strings.TrimRight(lines[first], "\r") != want {
			missing = append(missing, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Fatalf("every source file must carry SPDX-License-Identifier: Apache-2.0 as line 1 (line 2 behind a shebang):\n%s", strings.Join(missing, "\n"))
	}
}
