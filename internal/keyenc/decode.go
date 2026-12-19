// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keyenc

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The decoder reads what a terminal sends for typed input and splits it into
// key presses, pastes and other reports (ATTACH-KEYS-002). It understands
// the legacy xterm encodings and the kitty keyboard protocol's CSI u form.

// TokenKind says what a Token holds.
type TokenKind int

const (
	// TokKey is one key event; Raw holds the bytes that encoded it.
	TokKey TokenKind = iota
	// TokPaste is (part of) a bracketed paste, markers included.
	TokPaste
	// TokRaw is anything else: legacy mouse and focus reports, replies to
	// queries, sequences the decoder does not know.
	TokRaw
	// TokMouse is an SGR mouse report (TUI-MOUSE-001); Mouse holds it.
	TokMouse
)

// Token is one decoded piece of input.
type Token struct {
	Kind  TokenKind
	Key   Key
	Mouse Mouse
	Raw   []byte
}

// Mouse is one SGR mouse report.
type Mouse struct {
	// Button is the button number as the report gives it, without the
	// modifier and motion bits: 0 left, 1 middle, 2 right, 3 none (motion
	// with no button held), 64 to 67 the wheel (up, down, left, right),
	// 128 and up the extra buttons.
	Button  int
	X, Y    int // cell, counted from 0 at the top left
	Shift   bool
	Alt     bool
	Ctrl    bool
	Motion  bool // the pointer moved
	Release bool // the button was released
}

// Wheel reports whether the event is a wheel step.
func (m Mouse) Wheel() bool { return m.Button >= 64 && m.Button < 128 }

// Decoder splits terminal input into tokens. The zero value is ready.
type Decoder struct {
	buf     []byte
	inPaste bool
}

var (
	pasteStart = []byte("\x1b[200~")
	pasteEnd   = []byte("\x1b[201~")
)

// Feed adds input and returns the tokens it completes. Bytes that may be
// the start of a longer sequence are kept until more input arrives or
// Flush is called.
func (d *Decoder) Feed(p []byte) []Token {
	d.buf = append(d.buf, p...)
	var out []Token
	for len(d.buf) > 0 {
		if d.inPaste {
			if i := bytes.Index(d.buf, pasteEnd); i >= 0 {
				n := i + len(pasteEnd)
				out = append(out, Token{Kind: TokPaste, Raw: clone(d.buf[:n])})
				d.buf = d.buf[n:]
				d.inPaste = false
				continue
			}
			// Keep a tail that could be the start of the end marker.
			keep := 0
			for k := len(pasteEnd) - 1; k > 0; k-- {
				if k <= len(d.buf) && bytes.HasSuffix(d.buf, pasteEnd[:k]) {
					keep = k
					break
				}
			}
			if n := len(d.buf) - keep; n > 0 {
				out = append(out, Token{Kind: TokPaste, Raw: clone(d.buf[:n])})
				d.buf = d.buf[n:]
			}
			return out
		}
		t, n, ok := decodeOne(d.buf)
		if !ok {
			return out // incomplete
		}
		if bytes.Equal(d.buf[:n], pasteStart) {
			d.inPaste = true
			t = Token{Kind: TokPaste}
		}
		t.Raw = clone(d.buf[:n])
		d.buf = d.buf[n:]
		out = append(out, t)
	}
	return out
}

// Pending reports whether Feed kept bytes back.
func (d *Decoder) Pending() bool { return len(d.buf) > 0 }

// Flush returns the kept bytes after a pause in the input: a lone ESC is the
// Escape key, anything else unfinished passes through as raw bytes.
func (d *Decoder) Flush() []Token {
	if len(d.buf) == 0 {
		return nil
	}
	b := clone(d.buf)
	d.buf = nil
	if d.inPaste {
		return []Token{{Kind: TokPaste, Raw: b}}
	}
	if len(b) == 1 && b[0] == 0x1b {
		return []Token{{Kind: TokKey, Key: named("escape", Mods{}), Raw: b}}
	}
	if len(b) == 2 && b[0] == 0x1b && (b[1] == '[' || b[1] == 'O') {
		// Alt+[ or Alt+O typed alone.
		t, _, _ := decodePlain(b[1:])
		t.Key = withAlt(t.Key)
		t.Raw = b
		return []Token{t}
	}
	return []Token{{Kind: TokRaw, Raw: b}}
}

// EndPaste gives up on a bracketed paste whose end marker has not come:
// the bytes kept back are returned as its last part, and what follows is
// read as keys again. It returns nil when no paste is open.
func (d *Decoder) EndPaste() []Token {
	if !d.inPaste {
		return nil
	}
	d.inPaste = false
	b := clone(d.buf)
	d.buf = nil
	return []Token{{Kind: TokPaste, Raw: b}}
}

// InPaste reports whether a bracketed paste is open.
func (d *Decoder) InPaste() bool { return d.inPaste }

func clone(b []byte) []byte { return append([]byte(nil), b...) }

func press(code string, m Mods, text string, cp rune) Key {
	return Key{Key: code, Mods: m.String(), Text: text, UnshiftedCodepoint: int(cp), Action: "press"}
}

func named(code string, m Mods) Key {
	cp := rune(0)
	text := ""
	if code == "space" {
		cp = ' '
		if !m.Ctrl && !m.Alt && !m.Super {
			text = " "
		}
	}
	return press(code, m, text, cp)
}

func withAlt(k Key) Key {
	m := ParseMods(k.Mods)
	m.Alt = true
	k.Mods = m.String()
	k.Text = ""
	return k
}

// usShift maps the shifted symbols of a US layout to their unshifted key.
var usShift = map[rune]rune{
	'!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8', '(': '9', ')': '0',
	'_': '-', '+': '=', '{': '[', '}': ']', '|': '\\', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/',
	'~': '`',
}

var punctRune = map[rune]string{
	'`': "backquote", '\\': "backslash", '[': "bracket_left", ']': "bracket_right",
	',': "comma", '=': "equal", '-': "minus", '.': "period", '\'': "quote",
	';': "semicolon", '/': "slash",
}

// charKey is the press of a printable character.
func charKey(r rune, m Mods) Key {
	text := string(r)
	switch {
	case r >= 'a' && r <= 'z':
		return press("key_"+string(r), m, text, r)
	case r >= 'A' && r <= 'Z':
		m.Shift = true
		k := press("key_"+string(r-'A'+'a'), m, text, r-'A'+'a')
		k.ConsumedMods = "shift"
		return k
	case r >= '0' && r <= '9':
		return press("digit_"+string(r), m, text, r)
	case r == ' ':
		return named("space", m)
	}
	if c, ok := punctRune[r]; ok {
		return press(c, m, text, r)
	}
	if u, ok := usShift[r]; ok {
		m.Shift = true
		code := punctRune[u]
		if u >= '0' && u <= '9' {
			code = "digit_" + string(u)
		}
		k := press(code, m, text, u)
		k.ConsumedMods = "shift"
		return k
	}
	return press("unidentified", m, text, r)
}

// controlKey is the press that sends byte c below 0x20 or 0x7f.
func controlKey(c byte) Key {
	ctrl := Mods{Ctrl: true}
	switch c {
	case 0x00:
		return named("space", ctrl)
	case '\t':
		return named("tab", Mods{})
	case '\r':
		return named("enter", Mods{})
	case 0x1b:
		return named("escape", Mods{})
	case 0x7f:
		return named("backspace", Mods{})
	case 0x1c:
		return press("backslash", ctrl, "", '\\')
	case 0x1d:
		return press("bracket_right", ctrl, "", ']')
	case 0x1e:
		return press("digit_6", ctrl, "", '6')
	case 0x1f:
		return press("minus", ctrl, "", '-')
	}
	r := rune(c-1) + 'a'
	return press("key_"+string(r), ctrl, "", r)
}

// decodePlain decodes one key that does not start with ESC.
func decodePlain(b []byte) (Token, int, bool) {
	c := b[0]
	if c < 0x20 || c == 0x7f {
		return Token{Kind: TokKey, Key: controlKey(c)}, 1, true
	}
	if c < 0x80 {
		return Token{Kind: TokKey, Key: charKey(rune(c), Mods{})}, 1, true
	}
	if !utf8.FullRune(b) {
		return Token{}, 0, false
	}
	r, n := utf8.DecodeRune(b)
	if r == utf8.RuneError {
		return Token{Kind: TokRaw}, n, true
	}
	return Token{Kind: TokKey, Key: charKey(r, Mods{})}, n, true
}

// decodeOne decodes the token at the start of b; ok is false when b holds
// only the start of one.
func decodeOne(b []byte) (Token, int, bool) {
	if b[0] != 0x1b {
		return decodePlain(b)
	}
	if len(b) == 1 {
		return Token{}, 0, false
	}
	switch b[1] {
	case '[':
		return decodeCSI(b)
	case 'O':
		if len(b) < 3 {
			return Token{}, 0, false
		}
		if k, ok := ss3Key(b[2], Mods{}); ok {
			return Token{Kind: TokKey, Key: k}, 3, true
		}
		return Token{Kind: TokRaw}, 3, true
	case ']', 'P', '_', '^', 'X':
		// OSC, DCS, APC, PM, SOS: a string ended by BEL or ST.
		for i := 2; i < len(b); i++ {
			if b[i] == 0x07 {
				return Token{Kind: TokRaw}, i + 1, true
			}
			if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\' {
				return Token{Kind: TokRaw}, i + 2, true
			}
		}
		return Token{}, 0, false
	}
	// ESC then a key: that key with Alt.
	t, n, ok := decodePlain(b[1:])
	if !ok {
		return Token{}, 0, false
	}
	if t.Kind == TokKey {
		t.Key = withAlt(t.Key)
	}
	return t, n + 1, true
}

func ss3Key(f byte, m Mods) (Key, bool) {
	switch f {
	case 'P', 'Q', 'R', 'S':
		return named("f"+string(rune('1'+f-'P')), m), true
	case 'A':
		return named("arrow_up", m), true
	case 'B':
		return named("arrow_down", m), true
	case 'C':
		return named("arrow_right", m), true
	case 'D':
		return named("arrow_left", m), true
	case 'H':
		return named("home", m), true
	case 'F':
		return named("end", m), true
	case 'M':
		return named("numpad_enter", m), true
	}
	return Key{}, false
}

var tildeKeys = map[int]string{
	1: "home", 2: "insert", 3: "delete", 4: "end", 5: "page_up", 6: "page_down", 7: "home", 8: "end",
	11: "f1", 12: "f2", 13: "f3", 14: "f4", 15: "f5", 17: "f6", 18: "f7", 19: "f8", 20: "f9", 21: "f10",
	23: "f11", 24: "f12",
}

// modsParam reads an xterm/kitty modifier parameter (1 + bits).
func modsParam(s string) (Mods, string, bool) {
	if s == "" {
		return Mods{}, "press", true
	}
	ms, ev, _ := strings.Cut(s, ":")
	n, err := strconv.Atoi(ms)
	if err != nil || n < 1 {
		return Mods{}, "", false
	}
	n--
	m := Mods{Shift: n&1 != 0, Alt: n&2 != 0, Ctrl: n&4 != 0, Super: n&8 != 0}
	action := "press"
	switch ev {
	case "", "1":
	case "2":
		action = "repeat"
	case "3":
		action = "release"
	default:
		return Mods{}, "", false
	}
	return m, action, true
}

// decodeCSI decodes ESC [ ... final.
func decodeCSI(b []byte) (Token, int, bool) {
	if len(b) >= 3 && b[2] == 'M' {
		// X10 mouse report: three more bytes.
		if len(b) < 6 {
			return Token{}, 0, false
		}
		return Token{Kind: TokRaw}, 6, true
	}
	i := 2
	for ; i < len(b); i++ {
		c := b[i]
		if c >= 0x40 && c <= 0x7e {
			break
		}
		if c < 0x20 || c > 0x3f {
			// Not a well-formed CSI: pass ESC [ on as raw.
			return Token{Kind: TokRaw}, 2, true
		}
	}
	if i == len(b) {
		return Token{}, 0, false
	}
	n := i + 1
	params, final := string(b[2:i]), b[i]
	raw := Token{Kind: TokRaw}
	if params != "" && params[0] == '<' && (final == 'M' || final == 'm') {
		if m, ok := sgrMouse(params[1:], final == 'm'); ok {
			return Token{Kind: TokMouse, Mouse: m}, n, true
		}
		return raw, n, true
	}
	if params != "" && (params[0] < '0' || params[0] > '9') && params[0] != ';' {
		return raw, n, true // private forms: replies to queries
	}
	parts := strings.Split(params, ";")
	key := func(k Key, action string) (Token, int, bool) {
		k.Action = action
		return Token{Kind: TokKey, Key: k}, n, true
	}
	switch final {
	case 'A', 'B', 'C', 'D', 'H', 'F', 'P', 'Q', 'R', 'S':
		m, action, ok := Mods{}, "press", true
		if len(parts) == 2 {
			m, action, ok = modsParam(parts[1])
		} else if params != "" {
			ok = false
		}
		if !ok {
			return raw, n, true
		}
		k, _ := ss3Key(final, m)
		return key(k, action)
	case 'Z':
		if params == "" {
			return key(named("tab", Mods{Shift: true}), "press")
		}
	case '~':
		num, err := strconv.Atoi(parts[0])
		code, known := tildeKeys[num]
		if err != nil || !known || len(parts) > 2 {
			return raw, n, true
		}
		m, action, ok := Mods{}, "press", true
		if len(parts) == 2 {
			m, action, ok = modsParam(parts[1])
		}
		if !ok {
			return raw, n, true
		}
		return key(named(code, m), action)
	case 'u':
		return kittyKey(parts, n)
	}
	return raw, n, true
}

// sgrMouse decodes the parameters of CSI < b ; x ; y M (press or motion)
// or m (release).
func sgrMouse(params string, release bool) (Mouse, bool) {
	parts := strings.Split(params, ";")
	if len(parts) != 3 {
		return Mouse{}, false
	}
	var v [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Mouse{}, false
		}
		v[i] = n
	}
	if v[1] < 1 || v[2] < 1 {
		return Mouse{}, false
	}
	b := v[0]
	return Mouse{
		Button: b &^ (4 | 8 | 16 | 32), X: v[1] - 1, Y: v[2] - 1,
		Shift: b&4 != 0, Alt: b&8 != 0, Ctrl: b&16 != 0, Motion: b&32 != 0, Release: release,
	}, true
}

// kittyKey decodes CSI code[:alts] ; mods[:event] [; text] u.
func kittyKey(parts []string, n int) (Token, int, bool) {
	raw := Token{Kind: TokRaw}
	if len(parts) > 3 {
		return raw, n, true
	}
	codes := strings.Split(parts[0], ":")
	cp, err := strconv.Atoi(codes[0])
	if err != nil {
		return raw, n, true
	}
	m, action, ok := Mods{}, "press", true
	if len(parts) >= 2 {
		m, action, ok = modsParam(parts[1])
	}
	if !ok {
		return raw, n, true
	}
	var k Key
	switch cp {
	case 9:
		k = named("tab", m)
	case 13:
		k = named("enter", m)
	case 27:
		k = named("escape", m)
	case 127:
		k = named("backspace", m)
	case 32:
		k = named("space", m)
	default:
		if cp < 0x20 || cp >= 0xe000 && cp <= 0xf8ff || cp > 0x10ffff {
			return raw, n, true // kitty's private-use function keys
		}
		k = charKey(rune(cp), m)
		if mm := ParseMods(k.Mods); mm.Ctrl || mm.Alt || mm.Super {
			k.Text = ""
		}
	}
	if len(parts) == 3 && parts[2] != "" {
		var sb strings.Builder
		for _, c := range strings.Split(parts[2], ":") {
			if v, err := strconv.Atoi(c); err == nil {
				sb.WriteRune(rune(v))
			}
		}
		k.Text = sb.String()
	}
	k.Action = action
	return Token{Kind: TokKey, Key: k}, n, true
}

// EncodeMouse writes m as a program that asked for mouse reports reads
// it: SGR (1006) when sgr, else the legacy form, which cannot say where
// past column or row 223 and gives nil there.
func EncodeMouse(m Mouse, sgr bool) []byte {
	b := m.Button
	if m.Shift {
		b |= 4
	}
	if m.Alt {
		b |= 8
	}
	if m.Ctrl {
		b |= 16
	}
	if m.Motion {
		b |= 32
	}
	if sgr {
		end := byte('M')
		if m.Release {
			end = 'm'
		}
		out := fmt.Appendf(nil, "\x1b[<%d;%d;%d", b, m.X+1, m.Y+1)
		return append(out, end)
	}
	if m.Release {
		b = b&^3 | 3 // the legacy form does not say which button
	}
	if m.X+1 > 223 || m.Y+1 > 223 || b+32 > 255 {
		return nil
	}
	return []byte{0x1b, '[', 'M', byte(32 + b), byte(33 + m.X), byte(33 + m.Y)}
}
