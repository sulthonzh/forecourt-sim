// SPDX-License-Identifier: Apache-2.0
// Command forecourt-sim runs the forecourt simulators.
package main

import (
	"os"

	"github.com/sulthonzh/forecourt-sim/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
