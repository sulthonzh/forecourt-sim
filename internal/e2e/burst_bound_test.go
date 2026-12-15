// SPDX-License-Identifier: Apache-2.0
//go:build race

package e2e_test

import "time"

// burstBound is the wall-clock budget of the 300-message burst test
// under the race detector: instrumentation multiplies the per-request
// cost and a shared engine adds contention, so the non-race one
// second budget would flake without weakening what the test proves
// (a serialized surface would need tens of seconds, never five).
var burstBound = 5 * time.Second
