// SPDX-License-Identifier: Apache-2.0
//go:build !race

package e2e_test

import "time"

// burstBound is the wall-clock budget of the 300-message burst test
// without instrumentation: one second for 300 loopback round trips.
var burstBound = time.Second
