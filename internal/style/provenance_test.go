package style_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestBuildvcsEverywhere pins build provenance to policy (round 4,
// finding B7): the Makefile build target, the CI go job's build step
// and the Dockerfile build stage must all pass -buildvcs=false, so
// the make binary, the CI binary and the image binary agree on
// stamping by policy, not by accident (.dockerignore hides .git from
// the image build, so without the flag the image binary's VCS stamp
// would depend on whatever the build context happens to contain).
// Sites are checked tightly, not whole-file: comments are stripped
// with the activeLines helper, the Makefile arm reads only the build
// target's recipe (targetRecipe) and the ci.yml arm only the go
// job's block (jobBlock), so a stray mention in a comment or another
// target cannot satisfy the pin. Every active line carrying a
// "go build" invocation must carry the flag. (The helpers already
// jobBlock and activeLines.) The activeLines helper takes the scoped
// text and returns the comment-stripped text (a string), so the
// check splits it on newlines; a block with zero go-build lines
// fails the seen guard rather than passing vacuously.
func TestBuildvcsEverywhere(t *testing.T) {
	check := func(file, why, scoped string) {
		seen := false
		for _, line := range strings.Split(activeLines(scoped), "\n") {
			if strings.Contains(line, "go build") {
				seen = true
				if !strings.Contains(line, "-buildvcs=false") {
					t.Fatalf("%s (%s) must pass -buildvcs=false like the other two build sites: %s", file, why, line)
				}
			}
		}
		if !seen {
			t.Fatalf("%s (%s): no go build invocation found in the scoped lines", file, why)
		}
	}
	check("Makefile", "the build target", targetRecipe(t, readRepoFile(t, "Makefile"), "build"))
	check(".github/workflows/ci.yml", "the go job's build step", jobBlock(t, readRepoFile(t, ".github/workflows/ci.yml"), "go"))
	check("Dockerfile", "the image build stage", readRepoFile(t, "Dockerfile"))
	// the fourth build site: the release build. goreleaser has no
	// "go build" line, so the pin is the flags list itself.
	if !strings.Contains(activeLines(readRepoFile(t, ".goreleaser.yml")), "-buildvcs=false") {
		t.Fatalf(".goreleaser.yml (the release build) must pass -buildvcs=false like the other three build sites")
	}
}

// TestClientLicenseMatchesRoot holds the TypeScript package's LICENSE
// copy to the repository's root LICENSE (npm packs the package
// directory, not the repository root, so the tarball can only carry
// the license text if the file sits next to package.json; the copy
// exists for that reason and must never drift). The copy itself is
// added by this step's implementation below; until it lands, the
// read fails and the guard is this step's RED.
func TestClientLicenseMatchesRoot(t *testing.T) {
	root := readRepoFile(t, "LICENSE")
	pkg := readRepoFile(t, filepath.Join("clients", "typescript", "LICENSE"))
	if root != pkg {
		t.Fatal("clients/typescript/LICENSE must be a byte-identical copy of the root LICENSE; re-copy it")
	}
}

// TestClientNoticeMatchesRoot holds the TypeScript package's NOTICE
// copy to the repository's root NOTICE (npm packs the package
// directory, not the repository root, so the tarball can only carry
// the attribution notice if the file sits next to package.json; the
// copy exists for that reason and must never drift). The copy itself
// is added by this step's implementation below; until it lands, the
// read fails and the guard is this step's RED.
func TestClientNoticeMatchesRoot(t *testing.T) {
	root := readRepoFile(t, "NOTICE")
	pkg := readRepoFile(t, filepath.Join("clients", "typescript", "NOTICE"))
	if root != pkg {
		t.Fatal("clients/typescript/NOTICE must be a byte-identical copy of the root NOTICE; re-copy it")
	}
}
