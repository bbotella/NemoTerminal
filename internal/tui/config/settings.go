// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Settings are the UI's plain settings (TUI-CFG-001).
type Settings struct {
	RefreshInterval int // milliseconds between frames, at least
	MinWidth        int
	MinHeight       int
	TabBar          bool
	StatusBar       bool
	Sidebar         bool
	SidebarWidth    int
	SidebarMinWidth int
	SidebarSide     string // left or right
	Border          string // rounded, single, double, heavy or ascii
	Mouse           bool
	WheelLines      int
	ScrollbackLines int
	PaletteRecent   int
	CopyToClipboard bool   // copying also sets the outer terminal's clipboard (OSC 52)
	SaveClip        bool   // the copy buffer is kept with the UI's state for next time
	Prefix          string // "" for none; a canonical key otherwise
	ReloadOnChange  bool
}

// setting is one entry of the settings table: its name in client.lua,
// its default, what it is, and how it is read and written.
type setting struct {
	name, doc string
	kind      string // int, bool, string, choice, key
	choices   []string
	min, max  int
	get       func(*Settings) any
	set       func(*Settings, any)
}

func intSetting(name, doc string, min, max int, f func(*Settings) *int) setting {
	return setting{name: name, doc: doc, kind: "int", min: min, max: max,
		get: func(s *Settings) any { return *f(s) }, set: func(s *Settings, v any) { *f(s) = v.(int) }}
}

func boolSetting(name, doc string, f func(*Settings) *bool) setting {
	return setting{name: name, doc: doc, kind: "bool",
		get: func(s *Settings) any { return *f(s) }, set: func(s *Settings, v any) { *f(s) = v.(bool) }}
}

func choiceSetting(name, doc string, choices []string, f func(*Settings) *string) setting {
	return setting{name: name, doc: doc, kind: "choice", choices: choices,
		get: func(s *Settings) any { return *f(s) }, set: func(s *Settings, v any) { *f(s) = v.(string) }}
}

// settings lists every setting, in the order the template shows them.
var settings = []setting{
	intSetting("refresh_interval", "the shortest time between two frames, in milliseconds", 1, 1000,
		func(s *Settings) *int { return &s.RefreshInterval }),
	intSetting("min_width", "below this many columns only a message shows", 2, 10000, func(s *Settings) *int { return &s.MinWidth }),
	intSetting("min_height", "below this many rows only a message shows", 2, 10000, func(s *Settings) *int { return &s.MinHeight }),
	boolSetting("tab_bar", "show the tab bar at the top", func(s *Settings) *bool { return &s.TabBar }),
	boolSetting("status_bar", "show the status bar at the bottom", func(s *Settings) *bool { return &s.StatusBar }),
	boolSetting("sidebar", "show the session sidebar when the terminal is wide enough", func(s *Settings) *bool { return &s.Sidebar }),
	intSetting("sidebar_width", "the sidebar's width in columns, its edge included", 8, 200, func(s *Settings) *int { return &s.SidebarWidth }),
	intSetting("sidebar_min_width", "the sidebar hides while the terminal is narrower than this", 0, 10000,
		func(s *Settings) *int { return &s.SidebarMinWidth }),
	choiceSetting("sidebar_side", "which side the sidebar is on", []string{"left", "right"}, func(s *Settings) *string { return &s.SidebarSide }),
	choiceSetting("border", "the characters borders and dividers are drawn with", []string{"rounded", "single", "double", "heavy", "ascii"},
		func(s *Settings) *string { return &s.Border }),
	boolSetting("mouse", "use the mouse: clicks, dragging, the wheel", func(s *Settings) *bool { return &s.Mouse }),
	intSetting("wheel_lines", "rows the mouse wheel scrolls in scroll mode", 1, 100, func(s *Settings) *int { return &s.WheelLines }),
	intSetting("scrollback_lines", "the most rows of history scroll mode keeps", 100, 10000000,
		func(s *Settings) *int { return &s.ScrollbackLines }),
	intSetting("palette_recent", "how many recently run actions the palette lists first", 0, 1000,
		func(s *Settings) *int { return &s.PaletteRecent }),
	boolSetting("copy_to_clipboard", "copying also sets the outer terminal's clipboard (OSC 52)",
		func(s *Settings) *bool { return &s.CopyToClipboard }),
	boolSetting("save_clip", "the copy buffer is kept with the UI's state, on disk, for the next time it opens",
		func(s *Settings) *bool { return &s.SaveClip }),
	{name: "prefix", kind: "key", doc: `a key that, followed by the key of a default binding without its cmd or ctrl+shift, runs it, for terminals that cannot report those keys ("" for none; pressed twice, it goes to the pane)`,
		get: func(s *Settings) any { return s.Prefix }, set: func(s *Settings, v any) { s.Prefix = v.(string) }},
	boolSetting("reload_on_change", "load this file again whenever it is saved", func(s *Settings) *bool { return &s.ReloadOnChange }),
}

// DefaultSettings are the settings with no configuration.
func DefaultSettings() Settings {
	return Settings{
		RefreshInterval: 16, MinWidth: 20, MinHeight: 5, TabBar: true, StatusBar: true,
		Sidebar: true, SidebarWidth: 24, SidebarMinWidth: 100, SidebarSide: "left", Border: "rounded",
		Mouse: true, WheelLines: 3, ScrollbackLines: 200000, PaletteRecent: 30,
		CopyToClipboard: true, SaveClip: true, ReloadOnChange: true,
	}
}

func findSetting(name string) (setting, bool) {
	for _, s := range settings {
		if s.name == name {
			return s, true
		}
	}
	return setting{}, false
}

// check converts v, as Lua gave it (int, float64, bool or string), to the
// setting's type.
func (st setting) check(v any) (any, error) {
	switch st.kind {
	case "int":
		f, ok := v.(float64)
		if !ok || f != float64(int(f)) {
			return nil, fmt.Errorf("settings.%s takes a whole number, not %s", st.name, describe(v))
		}
		n := int(f)
		if n < st.min || n > st.max {
			return nil, fmt.Errorf("settings.%s takes a number from %d to %d, not %d", st.name, st.min, st.max, n)
		}
		return n, nil
	case "bool":
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("settings.%s takes true or false, not %s", st.name, describe(v))
		}
		return b, nil
	case "choice":
		s, ok := v.(string)
		if ok {
			for _, c := range st.choices {
				if s == c {
					return s, nil
				}
			}
		}
		return nil, fmt.Errorf("settings.%s takes one of %s, not %s", st.name, quoteAll(st.choices), describe(v))
	case "key":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("settings.%s takes a key such as \"ctrl+a\", not %s", st.name, describe(v))
		}
		if s == "" {
			return s, nil
		}
		k, err := clientcore.NormalizeKey(s)
		if err != nil {
			return nil, fmt.Errorf("settings.%s: %v", st.name, err)
		}
		return k, nil
	}
	return nil, fmt.Errorf("settings.%s cannot be set", st.name)
}

func describe(v any) string {
	switch v := v.(type) {
	case nil:
		return "nil"
	case string:
		return fmt.Sprintf("%q", v)
	case float64:
		return fmt.Sprint(v)
	case bool:
		return fmt.Sprint(v)
	}
	return "a table"
}

func quoteAll(s []string) string {
	q := make([]string, len(s))
	for i, c := range s {
		q[i] = fmt.Sprintf("%q", c)
	}
	return strings.Join(q, ", ")
}
