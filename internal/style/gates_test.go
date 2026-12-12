package style_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestToolchainTagsPinned holds the Makefile, the CI workflow and the
// Dockerfile to one toolchain (audit round 2, finding 8: the Makefile
// pins drifted to older minors that Renovate never sees, so the local
// gate and CI tested different Go lines). The test asserts agreement
// across the sources, not specific versions: a bump must touch every
// copy at once.
func TestToolchainTagsPinned(t *testing.T) {
	mk := activeLines(readRepoFile(t, "Makefile"))
	ci := activeLines(readRepoFile(t, ".github/workflows/ci.yml"))
	df := readRepoFile(t, "Dockerfile")

	goImg := mustFind(t, mk, `GOIMG \?= (\S+)`)
	pyImg := mustFind(t, mk, `PYIMG \?= (\S+)`)
	nodeImg := mustFind(t, mk, `NODEIMG \?= (\S+)`)

	if strings.Count(ci, "container: "+goImg) != 2 {
		t.Fatalf("both golang CI jobs must run %s (go and odoo-integration)", goImg)
	}
	if !strings.Contains(ci, "container: "+pyImg) {
		t.Fatalf("the python CI job must run %s", pyImg)
	}
	if !strings.Contains(ci, "container: "+nodeImg) {
		t.Fatalf("the typescript CI job must run %s", nodeImg)
	}
	if !strings.Contains(df, "FROM "+goImg) {
		t.Fatalf("the Dockerfile build stage must run %s", goImg)
	}
	// The go tarball the python job pulls for the live exchange must
	// be the same Go line as the gate image.
	tarball := mustFind(t, ci, `go(1\.[0-9]+)\.[0-9]+\.linux-amd64\.tar\.gz`)
	minor := strings.TrimPrefix(goImg, "golang:")
	minor = strings.SplitN(minor, "-", 2)[0]
	if tarball != minor {
		t.Fatalf("ci go tarball 1.x line %s != make go image line %s", tarball, minor)
	}
	// The coverage floor must be the same number in both gates.
	floor := mustFind(t, mk, `COVFLOOR \?= (\S+)`)
	if !strings.Contains(ci, "check-cover.sh /tmp/cover.out "+floor) {
		t.Fatalf("the ci.yml coverage floor does not match the Makefile COVFLOOR %s", floor)
	}
}

// TestCIGateParity holds the CI go job and make check to the same gate
// set (audit round 2, finding 9: the job re-implements the recipe
// inline, so a new gate on one side silently stays off the other).
// Comment text is stripped before matching, so a step that is
// commented out counts as absent.
func TestCIGateParity(t *testing.T) {
	mk := activeLines(readRepoFile(t, "Makefile"))
	ci := activeLines(readRepoFile(t, ".github/workflows/ci.yml"))
	for _, gate := range []string{
		"gofmt -l .", "go vet ./...",
		"go test ./... -coverprofile=/tmp/cover.out",
		"go test -race ./...", "genmatrix", "go build",
	} {
		if !strings.Contains(mk, gate) || !strings.Contains(ci, gate) {
			t.Fatalf("gate %q must run in both make check and the CI go job", gate)
		}
	}
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

// activeLines drops everything after a hash on each line, so YAML or
// Makefile comments do not satisfy the parity matches.
func activeLines(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func mustFind(t *testing.T, text, pattern string) string {
	t.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("pattern %q not found", pattern)
	}
	return m[1]
}
