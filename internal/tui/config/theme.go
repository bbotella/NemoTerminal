// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"image/color"
	"sort"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// The theme is a style for each part of the UI. Colours are the outer
// terminal's sixteen by name (so they follow its palette), one of 256 by
// number, or "#rrggbb".

type themeEntry struct {
	name, doc string
	def       uv.Style
}

var themeEntries = []themeEntry{
	{"border", "pane dividers and frames", uv.Style{Fg: ansi.BrightBlack}},
	{"focus_border", "the dividers and frame around the focused pane", uv.Style{Fg: ansi.Green}},
	{"tab_bar", "the tab bar's background", uv.Style{}},
	{"tab", "a tab", uv.Style{Fg: ansi.White}},
	{"tab_active", "the tab shown", uv.Style{Fg: ansi.Black, Bg: ansi.Green, Attrs: uv.AttrBold}},
	{"tab_activity", "a tab with output not seen yet", uv.Style{Fg: ansi.Yellow}},
	{"tab_bell", "a tab whose program rang the bell", uv.Style{Fg: ansi.Red, Attrs: uv.AttrBold}},
	{"status", "the status bar", uv.Style{Fg: ansi.White, Bg: ansi.BrightBlack}},
	{"status_session", "the session in the status bar", uv.Style{Attrs: uv.AttrBold}},
	{"sidebar", "the sidebar", uv.Style{}},
	{"sidebar_current", "the current session and window in the sidebar", uv.Style{Fg: ansi.Green, Attrs: uv.AttrBold}},
	{"sidebar_selected", "the sidebar row the keys are on", uv.Style{Fg: ansi.Black, Bg: ansi.White}},
	{"mark", "activity and bell marks in the sidebar", uv.Style{Fg: ansi.Yellow}},
	{"message", "a message in place of panes", uv.Style{Attrs: uv.AttrBold}},
	{"finder", "the palette and finders", uv.Style{}},
	{"finder_border", "their border, title and prompt", uv.Style{Fg: ansi.Green}},
	{"finder_detail", "the detail after each row, and the count", uv.Style{Fg: ansi.BrightBlack}},
	{"finder_match", "the letters a row matched", uv.Style{Fg: ansi.Green, Attrs: uv.AttrBold}},
	{"finder_selected", "the selected row", uv.Style{Fg: ansi.Black, Bg: ansi.White}},
	{"finder_selected_match", "the letters the selected row matched", uv.Style{Fg: ansi.Black, Bg: ansi.White, Attrs: uv.AttrBold}},
	{"prompt", "a prompt for text", uv.Style{Attrs: uv.AttrReverse}},
	{"scroll_match", "a search match in scroll mode", uv.Style{Fg: ansi.Black, Bg: ansi.Yellow}},
	{"scroll_current_match", "the match moved to", uv.Style{Fg: ansi.Black, Bg: ansi.BrightYellow, Attrs: uv.AttrBold}},
	{"scroll_position", "scroll mode's position, top right", uv.Style{Fg: ansi.Black, Bg: ansi.Yellow}},
}

// DefaultTheme is every theme entry with no configuration.
func DefaultTheme() map[string]uv.Style {
	m := map[string]uv.Style{}
	for _, e := range themeEntries {
		m[e.name] = e.def
	}
	return m
}

func findTheme(name string) bool {
	for _, e := range themeEntries {
		if e.name == name {
			return true
		}
	}
	return false
}

var colorNames = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"bright_black", "bright_red", "bright_green", "bright_yellow", "bright_blue", "bright_magenta", "bright_cyan", "bright_white"}

var attrNames = map[string]uint8{"bold": uv.AttrBold, "faint": uv.AttrFaint, "italic": uv.AttrItalic,
	"blink": uv.AttrBlink, "reverse": uv.AttrReverse, "strikethrough": uv.AttrStrikethrough}

// parseColor reads a colour: a name, a number from 0 to 255, "#rrggbb", or
// "default" (nil) for the terminal's own.
func parseColor(v any) (color.Color, error) {
	switch v := v.(type) {
	case float64:
		if v != float64(int(v)) || v < 0 || v > 255 {
			return nil, fmt.Errorf("a colour number is from 0 to 255, not %v", v)
		}
		return ansi.IndexedColor(uint8(v)), nil
	case string:
		if v == "default" || v == "" {
			return nil, nil
		}
		for i, n := range colorNames {
			if v == n {
				return ansi.BasicColor(uint8(i)), nil
			}
		}
		if len(v) == 7 && v[0] == '#' {
			if n, err := strconv.ParseUint(v[1:], 16, 32); err == nil {
				return color.RGBA{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n), A: 0xff}, nil
			}
		}
		return nil, fmt.Errorf("unknown colour %q: write a name (%s), a number from 0 to 255 or \"#rrggbb\"", v, strings.Join(colorNames, ", "))
	}
	return nil, fmt.Errorf("a colour is a name, a number or \"#rrggbb\", not %s", describe(v))
}

// parseStyle reads a style table: fg, bg, underline and the attributes.
func parseStyle(name string, t map[string]any) (uv.Style, error) {
	var st uv.Style
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := t[k]
		var err error
		switch k {
		case "fg":
			st.Fg, err = parseColor(v)
		case "bg":
			st.Bg, err = parseColor(v)
		case "underline":
			b, ok := v.(bool)
			if !ok {
				err = fmt.Errorf("underline takes true or false")
			} else if b {
				st.Underline = uv.UnderlineSingle
			}
		default:
			a, ok := attrNames[k]
			if !ok {
				return st, fmt.Errorf("theme.%s: unknown field %q; a style has fg, bg, underline, bold, faint, italic, blink, reverse and strikethrough", name, k)
			}
			b, ok := v.(bool)
			if !ok {
				err = fmt.Errorf("%s takes true or false", k)
			} else if b {
				st.Attrs |= a
			}
		}
		if err != nil {
			return st, fmt.Errorf("theme.%s.%s: %v", name, k, err)
		}
	}
	return st, nil
}

// styleLua writes st as a Lua table, for the template.
func styleLua(st uv.Style) string {
	var f []string
	if c := colorLua(st.Fg); c != "" {
		f = append(f, "fg = "+c)
	}
	if c := colorLua(st.Bg); c != "" {
		f = append(f, "bg = "+c)
	}
	if st.Underline != 0 {
		f = append(f, "underline = true")
	}
	for _, n := range []string{"bold", "faint", "italic", "blink", "reverse", "strikethrough"} {
		if st.Attrs&attrNames[n] != 0 {
			f = append(f, n+" = true")
		}
	}
	if len(f) == 0 {
		return "{}"
	}
	return "{ " + strings.Join(f, ", ") + " }"
}

func colorLua(c color.Color) string {
	switch c := c.(type) {
	case nil:
		return ""
	case ansi.BasicColor:
		return fmt.Sprintf("%q", colorNames[c])
	case ansi.IndexedColor:
		return strconv.Itoa(int(c))
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\"#%02x%02x%02x\"", r>>8, g>>8, b>>8)
}

// ParseStyle reads a style table (fg, bg, underline and the attributes);
// name is what errors call it. Client plugins use it for their segments.
func ParseStyle(name string, t map[string]any) (uv.Style, error) { return parseStyle(name, t) }
