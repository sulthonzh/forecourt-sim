// SPDX-License-Identifier: Apache-2.0

package style_test

import "testing"

// TestFirstSaleExamplesExist: the runnable walkthrough (issue #212)
// ships both client twins; the guard pins their presence so the
// examples cannot silently disappear.
func TestFirstSaleExamplesExist(t *testing.T) {
	readRepoFile(t, "examples/first-sale.py")
	readRepoFile(t, "examples/first-sale.mjs")
}
