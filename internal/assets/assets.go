// SPDX-License-Identifier: Apache-2.0
// Package assets embeds the default station configuration and the
// golden scenario.
package assets

import _ "embed"

// StationDefault is the embedded default station configuration
// (identical to contracts/v1/examples/station.json).
//
//go:embed station-default.json
var StationDefault []byte

// Golden is the built-in golden scenario.
//
//go:embed golden.json
var Golden []byte
