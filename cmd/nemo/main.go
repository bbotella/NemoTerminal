// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command nemo is the nemo server, CLI and attach client in one binary.
package main

import (
	"os"

	"github.com/bbotella/NemoTerminal/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
