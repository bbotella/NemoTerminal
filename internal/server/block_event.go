// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// block.event delivers an input event from a client to a terminal block,
// turned into the bytes a terminal sends its program (TERM-EVENT-001 to
// TERM-EVENT-005). Lua key bindings are not consulted.

type mouseEvent struct {
	Action  string          `json:"action"`
	Button  string          `json:"button"`
	X       int             `json:"x"`
	Y       int             `json:"y"`
	Mods    string          `json:"mods"`
	Buttons map[string]bool `json:"buttons"`
}

type wheelEvent struct {
	DeltaX float64 `json:"delta_x"`
	DeltaY float64 `json:"delta_y"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Mods   string  `json:"mods"`
}

// mBlockEvent implements block.event (TERM-EVENT-001).
func (s *Server) mBlockEvent(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		blockReq
		Event *struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"event"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	// The event is read before the block is looked up (TREE-M-REQUIRED-001).
	// Only a missing event is "required"; null reads as an empty one.
	if _, ok := readFields(payload)["event"]; !ok {
		return nil, proto.Errorf("bad_request", "event is required")
	}
	if req.Event == nil || req.Event.Type == "" {
		return nil, proto.Errorf("bad_request", "netapi: decoding args for \"block.event\": event type is required")
	}
	s.mu.Lock()
	_, b, _, perr := s.lookupBlock(blockReq{SessionID: req.SessionID, BlockID: req.BlockID})
	s.mu.Unlock()
	if perr != nil {
		return nil, perr
	}
	if b.remote != nil {
		return b.remote.forward("block.event", payload)
	}
	ev := *req.Event
	if !b.hasTerminalUI() {
		return nil, proto.Errorf("block_unavailable", "block %s has no terminal", b.ID)
	}
	t := b.term
	var bs []byte
	switch ev.Type {
	case "focus":
		var p struct {
			Action string `json:"action"`
		}
		if err := eventPayload(ev.Type, ev.Payload, &p); err != nil {
			return nil, err
		}
		switch p.Action {
		case "in", "out", "":
		default:
			return o(), nil
		}
		if b.external != nil {
			if st, err := b.external.ensureTerminal(); err == nil {
				_ = st.Focus(p.Action == "in")
			}
			return o(), nil
		}
		bs = t.focusBytes(p.Action)
	case "paste":
		var p struct {
			Text string `json:"text"`
		}
		if err := eventPayload(ev.Type, ev.Payload, &p); err != nil {
			return nil, err
		}
		if t.ui != nil && b.external == nil {
			t.ui.paste(c, p.Text)
			return o(), nil
		}
		bs = pasteBytes(p.Text, t.modesOn(2004)[2004])
	case "key":
		var k keyenc.Key
		if err := eventPayload(ev.Type, ev.Payload, &k); err != nil {
			return nil, err
		}
		if t.ui != nil {
			t.ui.key(c, k)
			return o(), nil
		}
		bs = t.keyBytes(k)
	case "mouse":
		var m mouseEvent
		if err := eventPayload(ev.Type, ev.Payload, &m); err != nil {
			return nil, err
		}
		switch m.Action {
		case "press", "release", "motion", "":
		default:
			return o(), nil
		}
		if t.ui != nil && t.ui.mouse(c, m) {
			return o(), nil
		}
		bs = t.mouseEventBytes(m)
	case "wheel":
		var w wheelEvent
		if err := eventPayload(ev.Type, ev.Payload, &w); err != nil {
			return nil, err
		}
		if t.ui != nil && t.ui.wheel(c, w) {
			return o(), nil
		}
		bs = wheelBytes(t.mouseState(), w)
		if len(bs) > 0 {
			t.noteMouse(w.X, w.Y)
		}
	default:
		return nil, proto.Errorf("bad_request", "event type %q is not supported by this server", ev.Type)
	}
	if len(bs) > 0 {
		if _, err := t.writeFrom(c, bs); err != nil {
			return nil, proto.Errorf("block_unavailable", "%v", err)
		}
	}
	return o(), nil
}

// eventPayload reads an event's payload; a missing or null one is empty.
func eventPayload(typ string, raw json.RawMessage, v any) *proto.Error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return proto.Errorf("bad_request", "decoding %s event payload: %v", typ, err)
	}
	return nil
}

// modesOn reports which of the given DEC private modes the program has on.
func (t *termBlock) modesOn(nums ...int) map[int]bool {
	out := make(map[int]bool, len(nums))
	for _, m := range t.vt.Modes() {
		if !m.ANSI {
			for _, n := range nums {
				if m.Number == n {
					out[n] = m.Set
				}
			}
		}
	}
	return out
}

// keyBytes encodes a key event for the block's program from its terminal's
// modes: with the terminal's own encoder when it has one (libghostty-vt),
// else with keyenc (TERM-KEY-001).
func (t *termBlock) keyBytes(k keyenc.Key) []byte {
	if e, ok := t.vt.(vt.KeyEncoder); ok {
		if bs, ok := e.EncodeKey(k); ok {
			return bs
		}
	}
	return keyenc.EncodeModes(k, keyenc.Modes{CursorKeys: t.modesOn(1)[1]})
}

// focusBytes records whether the block has focus and returns the report a
// program that turned on focus events (mode 1004) gets for a change; a block
// starts focused, and an event that changes nothing sends nothing
// (TERM-EVENT-002).
func (t *termBlock) focusBytes(action string) []byte {
	if action == "" {
		return nil
	}
	out := action == "out"
	t.mu.Lock()
	changed := t.unfocused != out
	t.unfocused = out
	t.mu.Unlock()
	if !changed || !t.modesOn(1004)[1004] {
		return nil
	}
	if out {
		return []byte("\x1b[O")
	}
	return []byte("\x1b[I")
}

// pasteUnsafe are the control characters a paste sends as spaces: those a
// terminal's line discipline or a shell acts on (interrupt, end of file,
// erase, quoting and the like), NUL, ESC, which could end a bracketed paste
// early, and DEL (TERM-EVENT-003).
var pasteUnsafe = [128]bool{0x00: true, 0x03: true, 0x04: true, 0x05: true, 0x08: true, 0x0f: true, 0x11: true,
	0x12: true, 0x13: true, 0x15: true, 0x16: true, 0x17: true, 0x1a: true, 0x1b: true, 0x1c: true, 0x7f: true}

// pasteBytes encodes pasted text (TERM-EVENT-003): its unsafe control
// characters as spaces, then between the bracketed paste markers when the
// program turned them on (mode 2004), or otherwise with each line feed sent
// as a carriage return, so CR LF becomes two (observed).
func pasteBytes(text string, bracketed bool) []byte {
	if text == "" {
		return nil
	}
	b := []byte(text)
	for i, c := range b {
		if c < 0x80 && pasteUnsafe[c] {
			b[i] = ' '
		}
	}
	text = string(b)
	if bracketed {
		return []byte("\x1b[200~" + text + "\x1b[201~")
	}
	return []byte(strings.ReplaceAll(text, "\n", "\r"))
}

// mouseModes is the mouse reporting a program asked for.
type mouseModes struct {
	track  int // 9, 1000, 1002 or 1003; 0 for none
	format int // 1006 (and 1016), 1015, 1005; 0 for the default
	// pixels is mode 1016: SGR reports give the cell's centre in pixels,
	// for cells cellW by cellH.
	pixels       bool
	cellW, cellH int
}

// mouseEventBytes encodes a mouse event and drops motion in the cell of the
// last report, outside pixel reporting (TERM-EVENT-004).
func (t *termBlock) mouseEventBytes(m mouseEvent) []byte {
	mm := t.mouseState()
	bs := mouseBytes(mm, m)
	if len(bs) == 0 {
		return nil
	}
	t.mu.Lock()
	same := t.hasLastMouse && t.lastMouse == [2]int{m.X, m.Y}
	t.mu.Unlock()
	if m.Action == "motion" && !mm.pixels && same {
		return nil
	}
	t.noteMouse(m.X, m.Y)
	return bs
}

// noteMouse records the cell of a mouse or wheel report.
func (t *termBlock) noteMouse(x, y int) {
	t.mu.Lock()
	t.lastMouse, t.hasLastMouse = [2]int{x, y}, true
	t.mu.Unlock()
}

func (t *termBlock) mouseState() mouseModes {
	on := t.modesOn(9, 1000, 1002, 1003, 1005, 1006, 1015, 1016)
	var m mouseModes
	for _, n := range []int{9, 1000, 1002, 1003} {
		if on[n] {
			m.track = n
		}
	}
	switch {
	case on[1016]:
		m.format, m.pixels = 1006, true
		m.cellW, m.cellH = t.cellSize()
	case on[1006]:
		m.format = 1006
	case on[1015]:
		m.format = 1015
	case on[1005]:
		m.format = 1005
	}
	return m
}

var buttonCodes = map[string]int{"left": 0, "middle": 1, "right": 2}

// modBits are the modifier bits of a mouse report.
func modBits(mods string) int {
	m := keyenc.ParseMods(mods)
	n := 0
	if m.Shift {
		n += 4
	}
	if m.Alt {
		n += 8
	}
	if m.Ctrl {
		n += 16
	}
	return n
}

// mouseBytes encodes a mouse event for the program's mouse modes
// (TERM-EVENT-004).
func mouseBytes(mm mouseModes, m mouseEvent) []byte {
	if mm.track == 0 || m.X < 0 || m.Y < 0 {
		return nil
	}
	code, ok := buttonCodes[m.Button]
	release := false
	switch m.Action {
	case "press":
		if !ok {
			return nil
		}
	case "release":
		if !ok || mm.track == 9 {
			return nil
		}
		release = true
	case "motion":
		held := false
		for _, name := range []string{"left", "middle", "right"} {
			if m.Buttons[name] {
				code, held = buttonCodes[name], true
				break
			}
		}
		if !held {
			code = 3
		}
		if mm.track != 1003 && !(mm.track == 1002 && held) {
			return nil
		}
		code += 32
	default:
		return nil
	}
	if mm.track != 9 {
		code += modBits(m.Mods)
	}
	return mouseReport(mm, code, m.X, m.Y, release)
}

// wheelBytes encodes a wheel event as one report: the vertical axis when it
// moved, else the horizontal one (TERM-EVENT-005).
func wheelBytes(mm mouseModes, w wheelEvent) []byte {
	if mm.track == 0 || mm.track == 9 || w.X < 0 || w.Y < 0 {
		return nil
	}
	mods := modBits(w.Mods)
	var out []byte
	for _, d := range []struct {
		delta    float64
		neg, pos int
	}{{w.DeltaY, 64, 65}, {w.DeltaX, 66, 67}} {
		switch {
		case d.delta < 0:
			out = mouseReport(mm, d.neg+mods, w.X, w.Y, false)
		case d.delta > 0:
			out = mouseReport(mm, d.pos+mods, w.X, w.Y, false)
		default:
			continue
		}
		break
	}
	return out
}

// mouseReport writes one report at cell (x, y), counted from 0.
func mouseReport(mm mouseModes, code, x, y int, release bool) []byte {
	format := mm.format
	switch format {
	case 1006:
		end := 'M'
		if release {
			end = 'm'
		}
		px, py := x+1, y+1
		if mm.pixels {
			px, py = x*mm.cellW+mm.cellW/2, y*mm.cellH+mm.cellH/2
		}
		return fmt.Appendf(nil, "\x1b[<%d;%d;%d%c", code, px, py, end)
	}
	if release {
		code = code&^3 | 3
	}
	switch format {
	case 1015:
		return fmt.Appendf(nil, "\x1b[%d;%d;%dM", code+32, x+1, y+1)
	case 1005:
		if x+33 > 2047 || y+33 > 2047 {
			return nil
		}
		return []byte("\x1b[M" + string(rune(code+32)) + string(rune(x+33)) + string(rune(y+33)))
	}
	if x+33 > 255 || y+33 > 255 {
		return nil
	}
	return []byte{0x1b, '[', 'M', byte(code + 32), byte(x + 33), byte(y + 33)}
}
