// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	"github.com/charmbracelet/x/ansi"
)

// Keep the exact rows last drawn. A click between a keymap change and the
// next repaint must not end up running another action at the same offset.
type shortcutPopup struct {
	x, y, width int
	rows        []panelShortcut
}

func (p *panel) drawHelp(out *strings.Builder, w, h int) {
	actions := p.shortcuts()
	p.helpIndex = max(0, min(p.helpIndex, len(actions)-1))
	visible := min(len(actions), max(0, h-2))
	start := max(0, p.helpIndex-visible+1)
	start = min(start, len(actions))
	rows := actions[start:min(len(actions), start+visible)]
	width, keyWidth := 34, 4
	for _, a := range actions {
		keyWidth = max(keyWidth, min(24, ansi.StringWidth(strings.Join(a.Keys, ", "))))
	}
	for _, a := range actions {
		width = max(width, keyWidth+min(52, ansi.StringWidth(a.Title))+9)
	}
	width = min(w, width)
	keyWidth = min(keyWidth, width/3)
	x, y := (w-width)/2, max(0, (h-visible-2)/2)
	p.popup = shortcutPopup{x: x, y: y + 1, width: width, rows: rows}
	if h < 2 || width < 4 {
		return
	}
	put := func(row int, line string) {
		fmt.Fprintf(out, "\x1b[%d;%dH%s\x1b[0m", row+1, x+1, line)
	}
	pad := func(s string, n int) string {
		text := blockui.Fit(s, max(0, n))
		return text + strings.Repeat(" ", max(0, n-ansi.StringWidth(text)))
	}
	frame := func(left, right, text string) string {
		label := blockui.Fit(text, width-2)
		return "\x1b[1;36m" + left + label + strings.Repeat("─", max(0, width-2-ansi.StringWidth(label))) + right
	}
	title := " Shortcuts "
	if visible < len(actions) {
		title = fmt.Sprintf(" Shortcuts %d/%d ", p.helpIndex+1, len(actions))
	}
	put(y, frame("╭", "╮", title))
	for i, a := range rows {
		style := "\x1b[0m"
		if a.DisabledReason != "" {
			style = "\x1b[2m"
		}
		if start+i == p.helpIndex {
			style += "\x1b[7m"
		}
		label := a.Title
		if a.Checked {
			label = "✓ " + label
		}
		text := " " + pad(strings.Join(a.Keys, ", "), keyWidth) + "  " + label
		if width < 18 {
			text = label
		}
		put(y+1+i, "\x1b[36m│"+style+pad(text, width-2)+"\x1b[0;36m│")
	}
	put(y+visible+1, frame("╰", "╯", " Enter run · Esc close "))
}

// runShortcut consumes p.mu. Both keyboard and pointer selections carry
// bound arguments, including the case of several keys for a single method.
func (p *panel) runShortcut(c *conn, a panelShortcut) {
	if a.DisabledReason != "" {
		p.status = a.DisabledReason
		p.drawLocked()
		p.mu.Unlock()
		return
	}
	p.help = false
	p.clicked = ""
	if a.Method == "shortcuts" {
		p.drawLocked()
		p.mu.Unlock()
		return
	}
	if _, ok := p.model.(*blockui.Viewer); ok && a.Method == "show_view" && len(a.Args) == 0 {
		p.execute(c, "next_view", blockui.Args{})
		return
	}
	p.executeBinding(c, a.Method, a.Args)
}

func (p *panel) clickShortcut(c *conn, x, y int) {
	box := p.popup
	i := y - box.y
	if x > box.x && x < box.x+box.width-1 && i >= 0 && i < len(box.rows) {
		p.runShortcut(c, box.rows[i])
		return
	}
	if x < box.x || x >= box.x+box.width || y < box.y-1 || i >= len(box.rows) {
		p.help = false
		p.drawLocked()
	}
	p.mu.Unlock()
}
