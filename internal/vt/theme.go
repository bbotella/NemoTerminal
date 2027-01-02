// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"bytes"
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Theme is a block's default colors (TERM-THEME-001).
type Theme struct {
	Foreground, Background, Cursor color.Color
	Palette                        map[int]color.Color
	// Scheme is "light", "dark" or "" (decided from Background).
	Scheme string
}

// builtinPalette holds the first 16 colors of a new terminal (observed on
// the reference); the rest are the standard 256-color cube and grays.
var builtinPalette = [16]uint32{
	0x1d1f21, 0xcc6666, 0xb5bd68, 0xf0c674, 0x81a2be, 0xb294bb, 0x8abeb7, 0xc5c8c6,
	0x666666, 0xd54e53, 0xb9ca4a, 0xe7c547, 0x7aa6da, 0xc397d8, 0x70c0b1, 0xeaeaea,
}

func builtinColor(i int) color.Color {
	if i < 16 {
		v := builtinPalette[i]
		return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xff}
	}
	r, g, b, _ := ansi.IndexedColor(uint8(i)).RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 0xff}
}

// paletteColor is palette entry i as programs see it: what the program set
// with OSC 4, else the theme's, else the built-in one. Called with t.mu held.
func (t *cvtTerm) paletteColor(i int) color.Color {
	if c, ok := t.oscPalette[i]; ok {
		return c
	}
	if c, ok := t.theme.Palette[i]; ok {
		return c
	}
	return builtinColor(i)
}

// Even an unowned terminal can answer color queries before the first
// client connects, including during shell and program startup.
func (th Theme) defaults() Theme {
	if th.Foreground == nil && th.Background == nil && th.Cursor == nil {
		th.Foreground = color.RGBA{0xff, 0xff, 0xff, 0xff}
		th.Background = color.RGBA{0x28, 0x2c, 0x34, 0xff}
	}
	if th.Cursor == nil {
		th.Cursor = th.Foreground
	}
	return th
}

// SetTheme replaces the default colors (TERM-THEME-001).
func (t *cvtTerm) SetTheme(th Theme) {
	t.mu.Lock()
	defer t.mu.Unlock()
	th = th.defaults()
	t.theme = th
	t.e.SetDefaultColors(th.Foreground, th.Background, th.Cursor)
}

// dark reports whether the theme counts as dark for color scheme queries.
func (th Theme) dark() bool {
	switch th.Scheme {
	case "light":
		return false
	case "dark":
		return true
	}
	if th.Background == nil {
		return true
	}
	r, g, b := rgb8(th.Background)
	// Relative luminance, by the sRGB weights.
	return 0.2126*float64(r)+0.7152*float64(g)+0.0722*float64(b) < 128
}

func xrgb(c color.Color) string {
	r, g, b := rgb8(c)
	return fmt.Sprintf("rgb:%02x%02x/%02x%02x/%02x%02x", r, r, g, g, b, b)
}

// handlePalette implements OSC 4 (set or query palette entries) and OSC 104
// (reset them). data is the body after "4;" or "104;". Called with t.mu
// held, during Write.
func (t *cvtTerm) handlePalette(reset bool, data []byte) {
	parts := bytes.Split(data, []byte{';'})
	if reset {
		if len(data) == 0 {
			t.oscPalette = map[int]color.Color{}
			return
		}
		for _, p := range parts {
			if i, err := strconv.Atoi(string(p)); err == nil {
				delete(t.oscPalette, i)
			}
		}
		return
	}
	for k := 0; k+1 < len(parts); k += 2 {
		i, err := strconv.Atoi(string(parts[k]))
		if err != nil || i < 0 || i > 255 {
			continue
		}
		spec := string(parts[k+1])
		if spec == "?" {
			t.e.Reply(fmt.Sprintf("\x1b]4;%d;%s\x07", i, xrgb(t.paletteColor(i))))
			continue
		}
		if c := ansi.XParseColor(spec); c != nil {
			if t.oscPalette == nil {
				t.oscPalette = map[int]color.Color{}
			}
			t.oscPalette[i] = c
		}
	}
}

// mode is one terminal mode the modes method lists (TERM-MODES-001), named
// and numbered as the reference names them.
type mode struct {
	name   string
	number int
	ansi   bool
	def    bool
}

var modeTable = []mode{
	{"disable_keyboard", 2, true, false},
	{"insert", 4, true, false},
	{"send_receive_mode", 12, true, true},
	{"linefeed", 20, true, false},
	{"cursor_keys", 1, false, false},
	{"132_column", 3, false, false},
	{"slow_scroll", 4, false, false},
	{"reverse_colors", 5, false, false},
	{"origin", 6, false, false},
	{"wraparound", 7, false, true},
	{"autorepeat", 8, false, false},
	{"mouse_event_x10", 9, false, false},
	{"cursor_blinking", 12, false, false},
	{"cursor_visible", 25, false, true},
	{"enable_mode_3", 40, false, false},
	{"reverse_wrap", 45, false, false},
	{"alt_screen_legacy", 47, false, false},
	{"keypad_keys", 66, false, false},
	{"backarrow_key_mode", 67, false, false},
	{"enable_left_and_right_margin", 69, false, false},
	{"mouse_event_normal", 1000, false, false},
	{"mouse_event_button", 1002, false, false},
	{"mouse_event_any", 1003, false, false},
	{"focus_event", 1004, false, false},
	{"mouse_format_utf8", 1005, false, false},
	{"mouse_format_sgr", 1006, false, false},
	{"mouse_alternate_scroll", 1007, false, true},
	{"mouse_format_urxvt", 1015, false, false},
	{"mouse_format_sgr_pixels", 1016, false, false},
	{"ignore_keypad_with_numlock", 1035, false, true},
	{"alt_esc_prefix", 1036, false, true},
	{"alt_sends_escape", 1039, false, false},
	{"reverse_wrap_extended", 1045, false, false},
	{"alt_screen", 1047, false, false},
	{"save_cursor", 1048, false, false},
	{"alt_screen_save_cursor_clear_enter", 1049, false, false},
	{"bracketed_paste", 2004, false, false},
	{"synchronized_output", 2026, false, false},
	{"grapheme_cluster", 2027, false, true},
	{"report_color_scheme", 2031, false, false},
	{"report_visibility", 2033, false, false},
	{"in_band_size_reports", 2048, false, false},
	{"kitty_paste_events", 5522, false, false},
	{"win32_input", 9001, false, false},
}

// modeSet reports whether m is on. Called with t.mu held.
func (t *cvtTerm) modeSet(m mode) bool {
	var am ansi.Mode = ansi.DECMode(m.number)
	if m.ansi {
		am = ansi.ANSIMode(m.number)
	}
	if set, ok := t.e.ModeState(am); ok {
		return set
	}
	return m.def
}

// ModeInfo is one entry of the modes method's reply.
type ModeInfo struct {
	Name    string `json:"name"`
	Number  int    `json:"number"`
	ANSI    bool   `json:"ansi,omitempty"`
	Set     bool   `json:"set"`
	Default bool   `json:"default,omitempty"`
}

// Modes lists every tracked mode, ANSI modes first (TERM-MODES-001).
func (t *cvtTerm) Modes() []ModeInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ModeInfo, 0, len(modeTable))
	for _, m := range modeTable {
		out = append(out, ModeInfo{Name: m.name, Number: m.number, ANSI: m.ansi, Set: t.modeSet(m), Default: m.def})
	}
	return out
}

// inputModes are the DEC private modes a snapshot sets again: the ones a
// program turns on to say how it wants input (keys, mouse, focus, paste),
// which a client showing it from a snapshot must know (DATA-TERM-002).
var inputModes = []int{1, 9, 66, 1000, 1002, 1003, 1004, 1005, 1006, 1015, 1016, 2004}

// writeTitle writes the sequence that sets the title, when there is one,
// so a client showing a snapshot has the title set before it opened
// (DATA-TERM-002). Control characters are left out: they would end it.
func writeTitle(b *strings.Builder, title string) {
	if title == "" {
		return
	}
	b.WriteString("\x1b]2;")
	for _, r := range title {
		if r >= 0x20 && r != 0x7f && (r < 0x80 || r >= 0xa0) {
			b.WriteRune(r)
		}
	}
	b.WriteString("\x1b\\")
}

// writeInputModes writes the sequences that set the input modes that are
// on, as set reports them.
func writeInputModes(b *strings.Builder, set func(number int) bool) {
	for _, n := range inputModes {
		if set(n) {
			fmt.Fprintf(b, "\x1b[?%dh", n)
		}
	}
}
