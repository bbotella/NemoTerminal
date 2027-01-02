// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"errors"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Pointer coordinates are cells in both the API and decoded SGR reports.
// Keep selection and the second click on the same row of the same view.
func (p *panel) mouse(c *conn, m mouseEvent) bool {
	if p.t.block.external != nil {
		return false
	}
	p.mu.Lock()
	p.startLocked()
	if p.closed.Load() || p.prompt != nil || m.Action != "press" || m.Button != "left" || m.X < 0 || m.Y < 0 {
		p.mu.Unlock()
		return true
	}
	if p.help {
		p.clickShortcut(c, m.X, m.Y)
		return true
	}
	pt := blockui.Point{X: m.X, Y: m.Y}
	var target string
	switch model := p.model.(type) {
	case *blockui.Browser:
		target = model.PointAt(pt)
	case *blockui.Viewer:
		target = model.PointAt(pt)
	default:
		p.mu.Unlock()
		return false
	}
	now := time.Now()
	if target != "" && p.clicked == target && now.Sub(p.clickTime) < 450*time.Millisecond {
		p.clicked = ""
		p.execute(c, "open_entry", blockui.Args{Path: target, At: &pt})
		return true
	}
	p.clicked, p.clickTime = target, now
	p.remember()
	p.drawLocked()
	p.mu.Unlock()
	return true
}

func (p *panel) wheel(c *conn, w wheelEvent) bool {
	if p.t.block.external != nil {
		return false
	}
	p.mu.Lock()
	p.startLocked()
	if p.closed.Load() || p.prompt != nil {
		p.mu.Unlock()
		return true
	}
	if p.help {
		if w.DeltaY > 0 {
			p.helpIndex++
		} else if w.DeltaY < 0 {
			p.helpIndex--
		}
		p.drawLocked()
		p.mu.Unlock()
		return true
	}
	var action string
	switch p.model.(type) {
	case *blockui.Browser:
		if w.DeltaY > 0 {
			action = "select_next"
		} else if w.DeltaY < 0 {
			action = "select_previous"
		}
	case *blockui.Viewer:
		switch {
		case w.DeltaY > 0:
			action = "scroll_down"
		case w.DeltaY < 0:
			action = "scroll_up"
		case w.DeltaX > 0:
			action = "scroll_right"
		case w.DeltaX < 0:
			action = "scroll_left"
		}
	default:
		p.mu.Unlock()
		return false
	}
	if action != "" {
		p.execute(c, action, blockui.Args{})
	} else {
		p.mu.Unlock()
	}
	return true
}

func (p *panel) mouseToken(c *conn, m keyenc.Mouse) {
	if m.Wheel() {
		w := wheelEvent{X: m.X, Y: m.Y}
		switch m.Button {
		case 64:
			w.DeltaY = -1
		case 65:
			w.DeltaY = 1
		case 66:
			w.DeltaX = -1
		case 67:
			w.DeltaX = 1
		}
		p.wheel(c, w)
		return
	}
	if m.Button == 0 && !m.Release && !m.Motion && !m.Shift {
		p.mouse(c, mouseEvent{Action: "press", Button: "left", X: m.X, Y: m.Y})
	}
}

func (p *panel) paste(c *conn, text string) {
	if text == "" {
		return
	}
	text = strings.ToValidUTF8(text, "�")
	// A pasted shortcut must not delete, rename, open or close a file.
	p.stroke(c, "paste", text, false)
}

func (p *panel) inputFrom(c *conn, data []byte) (int, error) {
	if x := p.t.block.external; x != nil {
		return x.write(c, data)
	}
	if p.closed.Load() {
		return 0, errors.New("block is closed")
	}
	n := len(data)
	var d keyenc.Decoder
	apply := func(tokens []keyenc.Token) {
		for _, tok := range tokens {
			if p.closed.Load() {
				break
			}
			switch tok.Kind {
			case keyenc.TokKey:
				k := tok.Key
				if k.Action != "release" {
					key := clientcore.BlockEventKey(clientcore.KeyEvent(k))
					p.stroke(c, key, k.Text, k.Action == "repeat")
				}
			case keyenc.TokMouse:
				p.mouseToken(c, tok.Mouse)
			case keyenc.TokPaste:
				val := bytes.TrimSuffix(bytes.TrimPrefix(tok.Raw, []byte("\x1b[200~")), []byte("\x1b[201~"))
				p.paste(c, string(val))
			}
		}
	}
	// Bound decoder allocations even for a long batch. Most large payloads
	// are bracketed pastes and are delivered to text fields in chunks.
	for len(data) > 0 && !p.closed.Load() {
		k := min(8192, len(data))
		apply(d.Feed(data[:k]))
		data = data[k:]
	}
	apply(d.Flush())
	return n, nil
}
