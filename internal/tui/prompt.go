// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/bbotella/NemoTerminal/internal/tui/input"
	"github.com/bbotella/NemoTerminal/internal/tui/layout"
)

// prompt asks for one line of text over the screen: Enter takes it,
// Escape cancels.
type prompt struct {
	cancel               func()
	placeholder, confirm string
	style                uv.Style // the box; text not yet typed over shows the other way
	title                string
	text                 []rune
	done                 func(string) // run off the loop with the answer (it may call the server)
	// onLoop, instead of done, runs on the loop as Enter is read, so that
	// the keys typed after it act on what it did.
	onLoop func(string)
	// fresh: the text is the starting one, shown selected, so that typing
	// replaces it and Backspace clears it.
	fresh bool
}

func (u *UI) promptInput(e input.Event) {
	p := u.prompt
	finish := func(ok bool) {
		u.prompt = nil
		u.syncMatching()
		switch {
		case !ok:
			if p.cancel != nil {
				p.cancel()
			}
		case p.onLoop != nil:
			p.onLoop(string(p.text))
		case p.done != nil:
			go p.done(string(p.text))
		}
	}
	switch e.Kind {
	case input.Paste:
		p.insert(string(e.Text))
	case input.Key, input.Perform:
		k := e.Key
		if k.Action == "release" {
			return
		}
		switch {
		case k.Key == "enter":
			finish(true)
		case k.Key == "escape" || (k.Key == "key_c" && k.Mods == "ctrl"):
			finish(false)
		case k.Key == "backspace" && p.fresh:
			p.text, p.fresh = nil, false
		case k.Key == "backspace":
			if len(p.text) > 0 {
				p.text = p.text[:len(p.text)-1]
			}
		case k.Key == "key_u" && k.Mods == "ctrl":
			p.text = nil
		case k.Key == "arrow_right" || k.Key == "end":
			p.fresh = false // keep the text and add to it
		case k.Text != "" && (k.Mods == "" || k.Mods == "shift"):
			p.insert(k.Text)
		}
	}
}

// insert adds text, without control characters or bytes that are not
// UTF-8, which must not reach the outer terminal.
func (p *prompt) insert(s string) {
	if p.fresh {
		p.text, p.fresh = nil, false
	}
	for _, r := range s {
		if r != utf8.RuneError && !unicode.IsControl(r) {
			p.text = append(p.text, r)
		}
	}
}

// Draw draws the prompt as a box in the middle of the screen.
func (p *prompt) Draw(buf *uv.Buffer, screen layout.Rect) {
	w := min(max(40, ansi.StringWidth(p.title)+6), screen.W-2)
	if w < 10 || screen.H < 3 {
		return
	}
	x, y := screen.X+(screen.W-w)/2, screen.Y+screen.H/2-1
	st := p.style
	put := func(cx, cy int, s string) {
		for _, r := range s {
			rw := ansi.StringWidth(string(r))
			if rw == 0 {
				continue
			}
			if cx+rw > x+w {
				break
			}
			buf.SetCell(cx, cy, &uv.Cell{Content: string(r), Width: rw, Style: st})
			cx += rw
		}
	}
	for cy := y; cy < y+3; cy++ {
		for cx := x; cx < x+w; cx++ {
			buf.SetCell(cx, cy, &uv.Cell{Content: " ", Width: 1, Style: st})
		}
	}
	put(x+1, y, p.title)
	text := string(p.text)
	if n := len([]rune(text)); n > w-4 {
		text = string([]rune(text)[n-(w-4):])
	}
	put(x+1, y+1, "> ")
	if p.fresh {
		st.Attrs ^= uv.AttrReverse
	}
	if text == "" && p.placeholder != "" {
		put(x+4, y+1, p.placeholder)
	}
	if p.confirm != "" {
		put(x+1, y+2, p.confirm)
	}
	put(x+3, y+1, text)
	st = p.style
	if !p.fresh {
		put(x+3+ansi.StringWidth(text), y+1, "▏")
	}
}
