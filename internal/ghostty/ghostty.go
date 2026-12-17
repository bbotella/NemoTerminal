// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package ghostty drives Ghostty through its AppleScript dictionary (Ghostty
// 1.4 and later on macOS). It is the window manager side of Option B: Ghostty
// windows, tabs and splits mirror a session's windows and layout, and every
// Ghostty surface runs `nemo attach` for one block (feature 014).
package ghostty

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Scripter runs AppleScript and returns its result.
type Scripter interface {
	Run(ctx context.Context, script string) (string, error)
}

// OSAScript runs scripts with /usr/bin/osascript.
type OSAScript struct{}

func (OSAScript) Run(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("osascript: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Direction is where a new split goes (the dictionary's split direction).
type Direction string

const (
	Right Direction = "right"
	Left  Direction = "left"
	Down  Direction = "down"
	Up    Direction = "up"
)

// Surface is what a new Ghostty surface runs.
type Surface struct {
	Command []string // argv; quoted for /bin/sh, which Ghostty runs it with
	Cwd     string
}

// Ghostty issues the dictionary's commands.
type Ghostty struct{ S Scripter }

// quote makes an AppleScript string literal.
func quote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// shellJoin quotes argv for /bin/sh.
func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && strings.IndexFunc(a, func(r rune) bool {
			return !(r == '/' || r == '-' || r == '_' || r == '.' || r == ':' || r == '=' ||
				r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		}) < 0 {
			parts[i] = a
			continue
		}
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

// configScript builds a surface configuration named cfg.
func configScript(s Surface) string {
	var b strings.Builder
	b.WriteString("\tset cfg to new surface configuration\n")
	fmt.Fprintf(&b, "\tset command of cfg to %s\n", quote(shellJoin(s.Command)))
	if s.Cwd != "" {
		fmt.Fprintf(&b, "\tset initial working directory of cfg to %s\n", quote(s.Cwd))
	}
	b.WriteString("\tset wait after command of cfg to false\n")
	return b.String()
}

func tell(body string) string {
	return "tell application \"Ghostty\"\n" + body + "end tell\n"
}

// NewWindow opens a window running s and returns the window, tab and
// terminal IDs.
func (g Ghostty) NewWindow(ctx context.Context, s Surface) (win, tab, term string, err error) {
	out, err := g.S.Run(ctx, tell(configScript(s)+
		"\tset w to new window with configuration cfg\n"+
		"\tset t to selected tab of w\n"+
		"\treturn (id of w) & \"\\t\" & (id of t) & \"\\t\" & (id of focused terminal of t)\n"))
	if err != nil {
		return "", "", "", err
	}
	f := strings.Split(out, "\t")
	if len(f) != 3 {
		return "", "", "", fmt.Errorf("unexpected reply %q", out)
	}
	return f[0], f[1], f[2], nil
}

// NewTab opens a tab running s in a window and returns the tab and terminal
// IDs.
func (g Ghostty) NewTab(ctx context.Context, win string, s Surface) (tab, term string, err error) {
	out, err := g.S.Run(ctx, tell(configScript(s)+
		fmt.Sprintf("\tset t to new tab in window id %s with configuration cfg\n", quote(win))+
		"\treturn (id of t) & \"\\t\" & (id of focused terminal of t)\n"))
	if err != nil {
		return "", "", err
	}
	f := strings.Split(out, "\t")
	if len(f) != 2 {
		return "", "", fmt.Errorf("unexpected reply %q", out)
	}
	return f[0], f[1], nil
}

// Split splits a terminal and returns the new terminal's ID.
func (g Ghostty) Split(ctx context.Context, term string, dir Direction, s Surface) (string, error) {
	return g.S.Run(ctx, tell(configScript(s)+
		fmt.Sprintf("\tset nt to split terminal id %s direction %s with configuration cfg\n", quote(term), dir)+
		"\treturn id of nt\n"))
}

// Focus focuses a terminal.
func (g Ghostty) Focus(ctx context.Context, term string) error {
	_, err := g.S.Run(ctx, tell(fmt.Sprintf("\tfocus terminal id %s\n", quote(term))))
	return err
}

// SelectTab makes a tab the selected one in its window.
func (g Ghostty) SelectTab(ctx context.Context, win, tab string) error {
	_, err := g.S.Run(ctx, tell(fmt.Sprintf("\tselect tab (tab id %s of window id %s)\n", quote(tab), quote(win))))
	return err
}

// CloseTab closes a tab and the terminals in it.
func (g Ghostty) CloseTab(ctx context.Context, win, tab string) error {
	_, err := g.S.Run(ctx, tell(fmt.Sprintf("\tclose tab (tab id %s of window id %s)\n", quote(tab), quote(win))))
	return err
}

// ResizeSplit moves the divider of the split nearest to a terminal whose
// orientation matches dir, by amount pixels in direction dir (Ghostty's
// resize_split action, seen in the live check).
func (g Ghostty) ResizeSplit(ctx context.Context, term string, dir Direction, amount int) error {
	_, err := g.S.Run(ctx, tell(fmt.Sprintf("\tperform action %s on terminal id %s\n",
		quote(fmt.Sprintf("resize_split:%s,%d", dir, amount)), quote(term))))
	return err
}

// CloseEnded closes a terminal whose program has ended and reports what it
// found: "closed", "running" (left open: closing a running surface could ask
// the user to confirm) or "gone". Ghostty 1.4 keeps a split open after its
// program ends even with "wait after command" off (GHOSTTY-CLOSE-003).
func (g Ghostty) CloseEnded(ctx context.Context, term string) (string, error) {
	return g.S.Run(ctx, tell(fmt.Sprintf("\tset x to %s\n", quote(term))+
		"\tif not (exists terminal id x) then return \"gone\"\n"+
		"\tif (pid of terminal id x) is not 0 then return \"running\"\n"+
		"\tclose terminal id x\n"+
		"\treturn \"closed\"\n"))
}

// State is what Ghostty has: its windows, tabs and terminals by ID.
type State struct {
	Windows map[string]bool   // window IDs
	Tabs    map[string]string // tab ID -> window ID
	Terms   map[string]string // terminal ID -> tab ID
}

// listScript prints one "window<TAB>tab<TAB>terminal" line per terminal.
const listScript = "\tset out to \"\"\n" +
	"\trepeat with w in windows\n" +
	"\t\trepeat with t in tabs of w\n" +
	"\t\t\trepeat with s in terminals of t\n" +
	"\t\t\t\tset out to out & (id of w) & \"\\t\" & (id of t) & \"\\t\" & (id of s) & \"\\n\"\n" +
	"\t\t\tend repeat\n" +
	"\t\tend repeat\n" +
	"\tend repeat\n" +
	"\treturn out\n"

// List returns the windows, tabs and terminals Ghostty has now.
func (g Ghostty) List(ctx context.Context) (State, error) {
	st := State{Windows: map[string]bool{}, Tabs: map[string]string{}, Terms: map[string]string{}}
	out, err := g.S.Run(ctx, tell(listScript))
	if err != nil {
		return st, err
	}
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			return st, fmt.Errorf("unexpected listing line %q", line)
		}
		st.Windows[f[0]] = true
		st.Tabs[f[1]] = f[0]
		st.Terms[f[2]] = f[1]
	}
	return st, nil
}

// Version returns Ghostty's version; it fails when scripting is unavailable.
func (g Ghostty) Version(ctx context.Context) (string, error) {
	return g.S.Run(ctx, tell("\treturn version\n"))
}
