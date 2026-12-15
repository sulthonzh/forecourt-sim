// SPDX-License-Identifier: Apache-2.0

package style_test

import "testing"

// TestContributionTemplatesExist: the issue and PR templates
// (issue #213) are the cohort's one missing standard surface; the
// guard pins their presence.
func TestContributionTemplatesExist(t *testing.T) {
	readRepoFile(t, ".github/ISSUE_TEMPLATE/bug_report.md")
	readRepoFile(t, ".github/ISSUE_TEMPLATE/feature_request.md")
	readRepoFile(t, ".github/PULL_REQUEST_TEMPLATE.md")
}
