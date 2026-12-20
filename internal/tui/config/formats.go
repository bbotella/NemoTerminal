// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Every text the UI shows on its own comes from a format (TUI-CFG-002):
// "{name}" is a value, "{time:%H:%M}" the time in strftime notation, and
// "{{" and "}}" are braces.

type format struct {
	name, def, doc string
	vars           []string // the placeholders it may use
}

// formats lists every format, in the order the template shows them.
var formats = []format{
	{"tab", "{label}", "a tab in the tab bar", []string{"label", "index"}},
	{"sidebar.session", "{label}", "a session in the sidebar", []string{"label"}},
	{"sidebar.window", "{label}", "a window of the current session in the sidebar", []string{"label", "index"}},
	{"layer", "{label}", "the title of a floating pane's frame", []string{"label"}},
	{"status.session", " {session} ", "the status bar's session segment", []string{"session"}},
	{"status.pane", " {title}", "the status bar's segment for the focused pane", []string{"title"}},
	{"status.exited", "{title} [exited {code}]", "the focused pane's title once its program has ended", []string{"title", "code"}},
	{"status.notice", "{notice}  ", "a message, shown at the right of the status bar for a while", []string{"notice"}},
	{"status.reconnecting", "reconnecting… ", "the status bar while the connection is being made again", nil},
	{"status.time", "{time:%H:%M} ", "the clock at the right of the status bar", []string{"time"}},
	{"message.connecting", "connecting…", "the screen before the session arrives", nil},
	{"message.no_pane", "this window has no pane", "an empty window", nil},
	{"message.not_terminal", "{label}\n{flavor}\nnot a terminal: nothing to show here", "a pane whose block is not a terminal; each line of it on a line of the pane", []string{"label", "flavor"}},
	{"message.too_small", "make the terminal larger", "the screen when the terminal is below min_width or min_height", nil},
	{"message.no_kitty", "this terminal does not report cmd and ctrl+shift keys: the default bindings need the kitty keyboard protocol (settings.prefix offers another way)",
		"said once when the outer terminal cannot report the default keys", nil},
	{"message.not_available", "{action} is not available yet", "an action the UI does not have yet", []string{"action"}},
	{"message.bad_argument", "{name}: {error}", "an argument typed for an action that it cannot take", []string{"name", "error"}},
	{"message.needs_session", "ui.switch_session needs a session", "ui.switch_session run without one", nil},
	{"message.no_session", "no session {session}", "ui.switch_session given a session that does not exist", []string{"session"}},
	{"message.alt_screen", "this pane shows the alternate screen, which has no scrollback", "scroll mode asked for on a full-screen program", nil},
	{"message.history_error", "could not read the pane's history: {error}", "scroll mode could not fetch the history", []string{"error"}},
	{"message.nothing_selected", "nothing is selected", "ui.copy with no selection", nil},
	{"message.copied", "copied {count} characters", "after copying", []string{"count"}},
	{"message.copied_one", "copied 1 character", "after copying a single character", nil},
	{"message.copied_local", "copied {count} characters, too many for the terminal's clipboard: ui.paste pastes them",
		"after copying more than the outer terminal's clipboard is likely to take", []string{"count"}},
	{"message.nothing_copied", "nothing has been copied", "ui.paste before anything was copied", nil},
	{"message.not_found", "not found: {query}", "a search with no match", []string{"query"}},
	{"message.config_error", "{error}", "client.lua could not be loaded; the configuration before stays", []string{"error"}},
	{"message.no_template", "no template {template}", "a template asked for by name that neither client.lua nor the server declares", []string{"template"}},
	{"message.no_finder", "no finder sources: plugins and the server declare none", "ui.find with nothing to offer", nil},
	{"message.finder_empty", "nothing to choose from", "a finder source that gave no entries", nil},
	{"message.template_error", "{error}", "a template could not be opened", []string{"error"}},
	{"message.config_loaded", "configuration loaded from {path}", "client.lua was loaded again", []string{"path"}},
	{"prompt.rename_tab", "Rename tab", "the prompt of ui.rename_tab", nil},
	{"prompt.search_down", "Search down", "the prompt of ui.search_forward", nil},
	{"prompt.search_up", "Search up", "the prompt of ui.search_backward", nil},
	{"prompt.template_argument", "{template}: {name}", "the prompt for an argument a template needs", []string{"template", "name"}},
	{"prompt.argument", "{action}: {name}", "the prompt for an argument an action needs", []string{"action", "name"}},
	{"finder.palette", "Actions", "the title of the command palette", nil},
	{"finder.sessions", "Sessions", "the title of the session finder", nil},
	{"finder.tabs", "Tabs", "the title of the tab finder", nil},
	{"finder.panes", "Panes", "the title of the pane finder", nil},
	{"finder.templates", "Templates", "the title of the template finder", nil},
	{"finder.sources", "Finder sources", "the title of the finder that lists the finder sources", nil},
	{"finder.template_source", "{source}", "a template's mark in the finder: where it was declared, client or server", []string{"source"}},
	{"scroll.position", "[{offset}/{total}]", "where scroll mode is: rows above the bottom and how many there are", []string{"offset", "total"}},
	{"scroll.new_output", "+[{offset}/{total}]", "the same, once output has arrived since scroll mode began", []string{"offset", "total"}},
}

// actionTitle matches the formats that rename an action in the palette:
// "action.ui.new_tab" and the like.
var actionTitle = regexp.MustCompile(`^action\.[A-Za-z0-9_.:-]+$`)

func findFormat(name string) (format, bool) {
	for _, f := range formats {
		if f.name == name {
			return f, true
		}
	}
	if actionTitle.MatchString(name) {
		return format{name: name, doc: "an action's title in the palette"}, true
	}
	return format{}, false
}

// DefaultFormats are the formats with no configuration.
func DefaultFormats() map[string]string {
	m := map[string]string{}
	for _, f := range formats {
		m[f.name] = f.def
	}
	return m
}

var placeholder = regexp.MustCompile(`\{\{|\}\}|\{([a-z_]+)(?::([^}]*))?\}`)

// checkFormat reports a placeholder f cannot fill, or an unmatched brace.
func checkFormat(f format, text string) error {
	rest := placeholder.ReplaceAllStringFunc(text, func(m string) string {
		if m == "{{" || m == "}}" {
			return ""
		}
		return "\x00" + m + "\x00"
	})
	for _, part := range strings.Split(rest, "\x00") {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") && len(part) > 2 && !strings.ContainsAny(part[1:len(part)-1], "{}") {
			name := placeholder.FindStringSubmatch(part)[1]
			ok := false
			for _, v := range f.vars {
				ok = ok || v == name
			}
			if !ok {
				if len(f.vars) == 0 {
					return fmt.Errorf("formats[%q] has no placeholders, not {%s}", f.name, name)
				}
				return fmt.Errorf("formats[%q] has no placeholder {%s}; it has {%s}", f.name, name, strings.Join(f.vars, "}, {"))
			}
			continue
		}
		if strings.ContainsAny(part, "{}") {
			return fmt.Errorf("formats[%q]: a lone brace (write {{ or }} for one)", f.name)
		}
	}
	return nil
}

// Expand fills text's placeholders from vals; {time:FORMAT} is now in
// strftime notation ({time} alone is %H:%M). A placeholder with no value
// is left out.
func Expand(text string, vals map[string]string, now time.Time) string {
	if !strings.ContainsAny(text, "{}") {
		return text
	}
	return placeholder.ReplaceAllStringFunc(text, func(m string) string {
		switch m {
		case "{{":
			return "{"
		case "}}":
			return "}"
		}
		sm := placeholder.FindStringSubmatch(m)
		if sm[1] == "time" {
			f := sm[2]
			if f == "" {
				f = "%H:%M"
			}
			return Strftime(f, now)
		}
		return vals[sm[1]]
	})
}

// Strftime writes t in strftime notation: %H %M %S %I %p %d %e %m %y %Y
// %a %A %b %B %j %Z and %%; anything else is written as it is.
func Strftime(f string, t time.Time) string {
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] != '%' || i == len(f)-1 {
			b.WriteByte(f[i])
			continue
		}
		i++
		switch f[i] {
		case 'H':
			fmt.Fprintf(&b, "%02d", t.Hour())
		case 'M':
			fmt.Fprintf(&b, "%02d", t.Minute())
		case 'S':
			fmt.Fprintf(&b, "%02d", t.Second())
		case 'I':
			h := t.Hour() % 12
			if h == 0 {
				h = 12
			}
			fmt.Fprintf(&b, "%02d", h)
		case 'p':
			b.WriteString(t.Format("PM"))
		case 'd':
			fmt.Fprintf(&b, "%02d", t.Day())
		case 'e':
			fmt.Fprintf(&b, "%2d", t.Day())
		case 'm':
			fmt.Fprintf(&b, "%02d", int(t.Month()))
		case 'y':
			fmt.Fprintf(&b, "%02d", t.Year()%100)
		case 'Y':
			b.WriteString(strconv.Itoa(t.Year()))
		case 'a':
			b.WriteString(t.Format("Mon"))
		case 'A':
			b.WriteString(t.Format("Monday"))
		case 'b':
			b.WriteString(t.Format("Jan"))
		case 'B':
			b.WriteString(t.Format("January"))
		case 'j':
			fmt.Fprintf(&b, "%03d", t.YearDay())
		case 'Z':
			b.WriteString(t.Format("MST"))
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte('%')
			b.WriteByte(f[i])
		}
	}
	return b.String()
}
