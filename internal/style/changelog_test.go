// SPDX-License-Identifier: Apache-2.0
package style_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// changelogContractPrefixes are the trees whose changes must land
// with a CHANGELOG.md entry: the wire schemas and the contract
// reference are the published integration surface.
var changelogContractPrefixes = []string{"contracts/", "docs/contract/"}

// changelogDrift returns the changed contract-surface paths when a
// change set touches the contract surface without changing
// CHANGELOG.md, and nothing when it does not.
func changelogDrift(changed []string) []string {
	changelog := false
	contract := false
	for _, f := range changed {
		if f == "CHANGELOG.md" {
			changelog = true
		}
		for _, p := range changelogContractPrefixes {
			if strings.HasPrefix(f, p) {
				contract = true
			}
		}
	}
	if !contract || changelog {
		return nil
	}
	var drift []string
	for _, f := range changed {
		for _, p := range changelogContractPrefixes {
			if strings.HasPrefix(f, p) {
				drift = append(drift, f)
			}
		}
	}
	return drift
}

// TestChangelogGuardTrips pins the guard on synthetic change sets:
// a contract touch without CHANGELOG.md drifts, the same touch with
// it does not, and an unrelated touch never drifts. No real
// contract edit is involved.
func TestChangelogGuardTrips(t *testing.T) {
	if got := changelogDrift([]string{"contracts/v1/controller.json", "internal/app/app.go"}); len(got) == 0 {
		t.Fatal("a contract touch without a CHANGELOG.md change must drift")
	}
	if got := changelogDrift([]string{"contracts/v1/controller.json", "CHANGELOG.md"}); len(got) != 0 {
		t.Fatalf("a contract touch with CHANGELOG.md must not drift: %v", got)
	}
	if got := changelogDrift([]string{"docs/contract/control.md", "README.md"}); len(got) == 0 {
		t.Fatal("a docs/contract touch without a CHANGELOG.md change must drift")
	}
	if got := changelogDrift([]string{"README.md", "Makefile"}); len(got) != 0 {
		t.Fatalf("an unrelated touch must not drift: %v", got)
	}
}

// changelogChangedFiles returns the repository files that changed
// between base and the committed HEAD. The triple-dot form diffs from
// the merge base, which is the pull request's fork point in CI and
// the parent commit for the local arms.
func changelogChangedFiles(t *testing.T, base string) []string {
	t.Helper()
	cmd := exec.Command("git", "diff", "--name-only", base+"...HEAD")
	cmd.Dir = repoRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git diff %s...HEAD: %v", base, err)
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			files = append(files, line)
		}
	}
	return files
}

// pushBefore reads the pushed-from sha the runner records in the
// event payload; empty when this is not a push event, the payload is
// unreadable, or the sha is the new-branch zero value.
func pushBefore(t *testing.T) string {
	t.Helper()
	path := os.Getenv("GITHUB_EVENT_PATH")
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var ev struct {
		Before string `json:"before"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return ""
	}
	if ev.Before == "" || strings.Trim(ev.Before, "0") == "" {
		return ""
	}
	// the sha must exist in the fetched history; a force-push drop
	// or a shallow fetch silently falls back to the parent arm
	cmd := exec.Command("git", "cat-file", "-e", ev.Before+"^{commit}")
	cmd.Dir = repoRoot(t)
	if cmd.Run() != nil {
		return ""
	}
	return ev.Before
}

// changelogBase resolves the comparison base: the pull request's
// target branch in CI (the merge base against origin/<base>), the
// pushed commit's recorded parent on push events, and HEAD~1
// locally. It reports false when no base can be resolved.
func changelogBase(t *testing.T) (string, bool) {
	t.Helper()
	root := repoRoot(t)
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		// the archived-tree gate ships no .git: the live diff is
		// impossible there and the synthetic fixture test above
		// carries the teeth
		t.Skip("no .git checkout: the archived-tree gate cannot diff history")
	}
	if base := os.Getenv("GITHUB_BASE_REF"); base != "" {
		return "origin/" + base, true
	}
	if os.Getenv("GITHUB_EVENT_NAME") == "push" {
		if before := pushBefore(t); before != "" {
			return before, true
		}
	}
	cmd := exec.Command("git", "rev-parse", "--verify", "HEAD~1")
	cmd.Dir = root
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return "HEAD~1", true
}

// TestChangelogGuardCoversTheRepository runs the guard over the real
// change range: the pull request's merge base in CI, the pushed
// commit's parent on push events, and HEAD~1 locally.
func TestChangelogGuardCoversTheRepository(t *testing.T) {
	base, ok := changelogBase(t)
	if !ok {
		t.Skip("no comparable base resolved")
	}
	drift := changelogDrift(changelogChangedFiles(t, base))
	for _, d := range drift {
		t.Errorf("%s changed against %s without a CHANGELOG.md change: add the entry to CHANGELOG.md", d, base)
	}
}
