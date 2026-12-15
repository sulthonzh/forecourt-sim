// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestToolchainTagsPinned holds the Makefile, the CI workflow, the
// Dockerfile and the compose-e2e runner to one toolchain (audit
// round 2, finding 8: the Makefile
// pins drifted to older minors that Renovate never sees, so the local
// gate and CI tested different Go lines). The test asserts agreement
// across the sources, not specific versions: a bump must touch every
// copy at once. Comment text is stripped, so a commented-out tag
// counts as absent.
func TestToolchainTagsPinned(t *testing.T) {
	mk := activeLines(readRepoFile(t, "Makefile"))
	ci := activeLines(readRepoFile(t, ".github/workflows/ci.yml"))
	df := activeLines(readRepoFile(t, "Dockerfile"))
	run := activeLines(readRepoFile(t, "tools/compose-e2e/run.sh"))

	goImg := mustFind(t, mk, `GOIMG \?= (\S+)`)
	pyImg := mustFind(t, mk, `PYIMG \?= (\S+)`)
	nodeImg := mustFind(t, mk, `NODEIMG \?= (\S+)`)

	// the compose-e2e probe image is a fourth copy of the python
	// line (wave-1 review residual): a tag bump must touch it with
	// the rest
	runPyImg := mustFind(t, run, `PYIMG=\$\{PYIMG:-([^\s}]+)\}`)
	if runPyImg != pyImg {
		t.Fatalf("tools/compose-e2e/run.sh PYIMG default %s != Makefile PYIMG %s", runPyImg, pyImg)
	}

	// every pinned ref carries its manifest-list digest (wave 5
	// SEC-7): a floating tag fails here. Renovate's pinDigests
	// maintains the digests after this wave; the gitleaks image was
	// already pinned and stays the shape to copy.
	for name, img := range map[string]string{"GOIMG": goImg, "PYIMG": pyImg, "NODEIMG": nodeImg} {
		if !strings.Contains(img, "@sha256:") {
			t.Fatalf("%s must be digest-pinned (tag@sha256:...), got %s", name, img)
		}
	}
	if !strings.Contains(runPyImg, "@sha256:") {
		t.Fatalf("tools/compose-e2e/run.sh PYIMG default must be digest-pinned, got %s", runPyImg)
	}

	// full-line matches: a shorter prefix tag must not satisfy a
	// longer one (round 3, hardening note a: golang:1.27 used to
	// satisfy golang:1.27-bookworm). The go job declares its
	// container in map form (it needs the cache volume options), so
	// the image line is the match there; the other jobs keep the
	// plain string form.
	containerLines := func(img string) int {
		n := 0
		for _, line := range strings.Split(ci, "\n") {
			switch strings.TrimSpace(line) {
			case "container: " + img, "image: " + img:
				n++
			}
		}
		return n
	}
	if containerLines(goImg) != 2 {
		t.Fatalf("both golang CI jobs must run %s (go and odoo-integration)", goImg)
	}
	if containerLines(pyImg) != 1 {
		t.Fatalf("the python CI job must run %s", pyImg)
	}
	if containerLines(nodeImg) != 1 {
		t.Fatalf("the typescript CI job must run %s", nodeImg)
	}
	fromOK := false
	for _, line := range strings.Split(df, "\n") {
		if line == "FROM "+goImg || strings.HasPrefix(line, "FROM "+goImg+" ") {
			fromOK = true
		}
	}
	if !fromOK {
		t.Fatalf("the Dockerfile build stage must run %s", goImg)
	}
	// every ci.yml job container carries the digest too: the go job's
	// map-form image line and the python, typescript, odoo and
	// gitleaks jobs' plain container: lines
	for _, line := range strings.Split(ci, "\n") {
		trimmed := strings.TrimSpace(line)
		ref := ""
		if v, ok := strings.CutPrefix(trimmed, "image: "); ok {
			ref = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(trimmed, "container: "); ok {
			ref = strings.TrimSpace(v)
		}
		if ref != "" && !strings.Contains(ref, "@sha256:") {
			t.Fatalf("every ci.yml job container must be digest-pinned (tag@sha256:...), got %q", trimmed)
		}
	}
	// The go tarball the python job pulls for the live exchange must
	// be the same Go line as the gate image.
	tarball := mustFind(t, ci, `go(1\.[0-9]+)\.[0-9]+\.linux-amd64\.tar\.gz`)
	minor := strings.TrimPrefix(goImg, "golang:")
	minor = strings.SplitN(minor, "-", 2)[0]
	if tarball != minor {
		t.Fatalf("ci go tarball 1.x line %s != make go image line %s", tarball, minor)
	}
}

// TestCIGateParity holds the make check recipe and the CI go job to
// the same gate set (audit round 2, finding 9: the job re-implements
// the recipe inline, so a new gate on one side silently stays off the
// other). Matches are scoped to the check recipe and the go job's
// steps, never the whole files: the standalone vet, matrix and build
// targets must not satisfy the parity (gate-review round 1, S1).
func TestCIGateParity(t *testing.T) {
	mk := activeLines(readRepoFile(t, "Makefile"))
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	check := targetRecipe(t, mk, "check") + "\n"
	goJob := jobBlock(t, ci, "go") + "\n"

	// the lists differ only in the coverage floor form ($(COVFLOOR) in the recipe, the literal in CI), which the floor boundary check below covers
	for _, gate := range []string{
		"gofmt -l .", "go vet ./...",
		"go test ./... -coverprofile=/tmp/cover.out",
		"sh tools/check-cover.sh /tmp/cover.out $(COVFLOOR)",
		"go test -race ./...", "genmatrix",
		"diff /tmp/matrix.md docs/faithfulness-matrix.md",
		"go run ./tools/doccheck",
		"go build",
	} {
		if !strings.Contains(check, gate) {
			t.Fatalf("gate %q must run in the make check recipe", gate)
		}
	}
	for _, gate := range []string{
		"gofmt -l .", "go vet ./...",
		"go test ./... -coverprofile=/tmp/cover.out",
		"sh tools/check-cover.sh /tmp/cover.out",
		"go test -race ./...", "genmatrix",
		"diff /tmp/matrix.md docs/faithfulness-matrix.md",
		"go run ./tools/doccheck",
		"go build",
	} {
		if !strings.Contains(goJob, gate) {
			t.Fatalf("gate %q must run in the CI go job", gate)
		}
	}
	// The coverage floor must be the same number in both gates, with
	// a trailing line boundary so 7 cannot satisfy 78.
	floor := mustFind(t, mk, `COVFLOOR \?= (\S+)`)
	if !strings.Contains(goJob, "check-cover.sh /tmp/cover.out "+floor+"\n") {
		t.Fatalf("the ci go job coverage floor does not match the Makefile COVFLOOR %s", floor)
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

// targetRecipe returns one Makefile target's recipe block: the
// target line plus the indented lines that follow it, comments
// stripped. A line at column zero ends the block.
func targetRecipe(t *testing.T, mk, target string) string {
	t.Helper()
	var out []string
	inTarget := false
	for _, line := range strings.Split(mk, "\n") {
		switch {
		case strings.HasPrefix(line, target+":"):
			inTarget = true
			out = append(out, line)
		case inTarget && (strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ")):
			out = append(out, line)
		case inTarget:
			inTarget = false
		}
	}
	if len(out) == 0 {
		t.Fatalf("target %s not found in the Makefile", target)
	}
	return activeLines(strings.Join(out, "\n"))
}

var jobHeader = regexp.MustCompile(`^  [A-Za-z][A-Za-z0-9_-]*:$`)

// jobBlock returns one CI job's block: from its two-space-indented
// header line to the next job header, comments stripped.
func jobBlock(t *testing.T, ci, job string) string {
	t.Helper()
	var out []string
	inJob := false
	for _, line := range strings.Split(ci, "\n") {
		if line == "  "+job+":" {
			inJob = true
			out = append(out, line)
			continue
		}
		if inJob && jobHeader.MatchString(line) {
			break
		}
		if inJob {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		t.Fatalf("job %s not found in ci.yml", job)
	}
	return activeLines(strings.Join(out, "\n"))
}

// TestGoTarballChecksummed holds the CI go tarball download to a
// published checksum (audit round 3, finding 7: the download was
// version-pinned but integrity-free). The python job must verify
// the tarball with sha256sum before extracting it.
func TestGoTarballChecksummed(t *testing.T) {
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	py := jobBlock(t, ci, "python-client") + "\n"
	tarball := mustFind(t, py, `go(1\.[0-9]+\.[0-9]+)\.linux-amd64\.tar\.gz`)
	if !strings.Contains(py, "sha256sum -c") {
		t.Fatalf("the python job must verify the %s tarball with sha256sum -c", tarball)
	}
	if !regexp.MustCompile(`[0-9a-f]{64}  /tmp/go\.tgz`).MatchString(py) {
		t.Fatalf("the python job must pin the %s checksum: 64 hex digits, two spaces, the filename", tarball)
	}
}
