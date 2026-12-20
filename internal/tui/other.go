// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// otherPane stands in for a block that is not a terminal, such as an fs,
// tunnel or onboarding block placed in a window: it has no stream to
// open, so its pane says what it is (TUI-RENDER-005).
type otherPane struct {
	text string
}

// View draws each line of the text on a line of the pane, with no cursor.
func (p *otherPane) View(all bool, f func(y int, row []vt.Cell)) vt.Cursor {
	for y, line := range strings.Split(p.text, "\n") {
		var row []vt.Cell
		for _, r := range line {
			w := ansi.StringWidth(string(r))
			if w == 0 {
				continue
			}
			row = append(row, vt.Cell{Content: string(r), Width: w})
			for i := 1; i < w; i++ {
				row = append(row, vt.Cell{})
			}
		}
		f(y, row)
	}
	return vt.Cursor{}
}

// viewBlock finds block id among a layer's blocks.
func viewBlock(l clientcore.ViewLayer, id string) *clientcore.ViewBlock {
	for i := range l.Blocks {
		if l.Blocks[i].BlockID == id {
			return &l.Blocks[i]
		}
	}
	return nil
}
