// SPDX-License-Identifier: Apache-2.0
// Package version holds the single product version stamp. The git
// tag is the product version: the release train stamps it here at
// link time, e.g.
//
//	-ldflags "-X github.com/sulthonzh/forecourt-sim/internal/version.Value=0.1.0"
//
// GET /healthz and forecourt-sim --version report it. Nothing else
// reads it.
package version

// Value is the product version: the git tag stamped at link time,
// "dev" on unstamped builds.
var Value = "dev"
