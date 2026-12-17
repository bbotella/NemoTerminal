// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"os"

	"golang.org/x/term"
)

// colorMode is the value of --color (CLI-COLOR-001).
type colorMode string

const (
	colorAuto   colorMode = "auto"
	colorAlways colorMode = "always"
	colorNever  colorMode = "never"
)

func (m *colorMode) String() string { return string(*m) }
func (m *colorMode) Type() string   { return "string" }

func (m *colorMode) Set(v string) error {
	switch colorMode(v) {
	case colorAuto, colorAlways, colorNever:
		*m = colorMode(v)
		return nil
	}
	return fmt.Errorf("unknown color mode %q: use auto, always or never", v)
}

// useColor reports whether output to f is colored: always, never, or, for
// auto, when f is a terminal and NO_COLOR is unset.
func (m colorMode) useColor(f any) bool {
	switch m {
	case colorAlways:
		return true
	case colorNever:
		return false
	}
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	file, ok := f.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// errorPrefix is "Error:", in bold red when stderr takes color.
func (g *globals) errorPrefix() string {
	if g.color.useColor(g.stderr) {
		return "\x1b[1;31mError:\x1b[0m"
	}
	return "Error:"
}
