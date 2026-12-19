// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseGhosttyKeybind(t *testing.T) {
	for in, want := range map[string][2]string{
		"keybind = super+t=new_tab":                        {"super+t", "new_tab"},
		"keybind = super+shift+p=toggle_command_palette":   {"shift+super+p", "toggle_command_palette"},
		"keybind = super+==increase_font_size:1":           {"super+=", "increase_font_size:1"},
		"keybind = super++=increase_font_size:1":           {"super++", "increase_font_size:1"},
		"keybind = super+digit_1=goto_tab:1":               {"super+1", "goto_tab:1"},
		"keybind = global:cmd+opt+arrow_up=goto_split:up":  {"alt+super+arrow_up", "goto_split:up"},
		"keybind = super+shift+[=previous_tab":             {"shift+super+[", "previous_tab"},
		"keybind = ctrl+tab=next_tab":                      {"ctrl+tab", "next_tab"},
		"keybind = super+,=open_config:os_open":            {"super+,", "open_config:os_open"},
		"keybind = physical:control+shift+KeyA=select_all": {"ctrl+shift+keya", "select_all"},
	} {
		tr, a, ok := parseGhosttyKeybind(in)
		if !ok || tr != want[0] || a != want[1] {
			t.Errorf("%q: %q %q %v, want %q %q", in, tr, a, ok, want[0], want[1])
		}
	}
	for _, in := range []string{"", "font-size = 12", "keybind = ctrl+a>n=new_window", "keybind ctrl+a"} {
		if tr, _, ok := parseGhosttyKeybind(in); ok {
			t.Errorf("%q: read as %q", in, tr)
		}
	}
}

func TestGhosttyTrigger(t *testing.T) {
	for in, want := range map[string]string{
		"cmd+t": "super+t", "shift+cmd+p": "shift+super+p", "alt+cmd+left": "alt+super+arrow_left",
		"ctrl+shift+pagedown": "ctrl+shift+page_down", "cmd+[": "super+[", "ctrl+tab": "ctrl+tab",
		"shift+cmd+enter": "shift+super+enter",
	} {
		if got, ok := ghosttyTrigger(in); !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	if got, ok := ghosttyTrigger("cmd+[KeyA]"); ok {
		t.Errorf("a physical key became %q", got)
	}
}

// fakeGhostty writes a ghostty that lists bindings, and nothing else.
func fakeGhostty(t *testing.T, bindings string) string {
	t.Helper()
	dir := t.TempDir()
	list := filepath.Join(dir, "list")
	writeFile(t, list, bindings)
	p := filepath.Join(dir, "ghostty")
	script := "#!/bin/sh\n[ \"$1\" = +list-keybinds ] || exit 9\nexec /bin/cat " + list + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// covers: TUI-KEY-003
func TestGhosttyConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEMO_CONFIG_DIR", dir)
	old := ghosttyApp
	ghosttyApp = ""
	t.Cleanup(func() { ghosttyApp = old })
	g := fakeGhostty(t, `keybind = super+t=new_tab
keybind = super+shift+p=toggle_command_palette
keybind = super+c=copy_to_clipboard
keybind = ctrl+tab=next_tab
keybind = super+d=unbind
keybind = super+k=clear_screen
`)
	// Only what both bind: Ghostty's super+c and super+k are not the UI's,
	// and super+d is already left to the program.
	code, out, errOut := nemo(t, "ghostty", "config", "--ghostty", g)
	if code != 0 {
		t.Fatalf("%d %s", code, errOut)
	}
	want := `# Hand these keys to nemo attach instead of Ghostty's own actions.
# Written by nemo ghostty config; they apply to every Ghostty window.
# ui.next_tab: Ghostty's next_tab
keybind = ctrl+tab=unbind
# ui.palette: Ghostty's toggle_command_palette
keybind = shift+super+p=unbind
# ui.new_tab: Ghostty's new_tab
keybind = super+t=unbind
`
	if out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	// client.lua: a default taken away, a key added.
	writeFile(t, filepath.Join(dir, "client.lua"), "bind['cmd+t'] = false\nbind['cmd+k'] = 'ui.redraw'\n")
	_, out, _ = nemo(t, "ghostty", "config", "--ghostty", g)
	if strings.Contains(out, "super+t=") || !strings.Contains(out, "# ui.redraw: Ghostty's clear_screen\nkeybind = super+k=unbind\n") {
		t.Errorf("with client.lua:\n%s", out)
	}
	// --all: every cmd and ctrl+shift key, Ghostty not asked.
	_, out, _ = nemo(t, "ghostty", "config", "--all", "--ghostty", "/nonexistent")
	for _, l := range []string{"keybind = super+d=unbind", "keybind = ctrl+shift+q=unbind", "keybind = super+k=unbind"} {
		if !strings.Contains(out, l+"\n") {
			t.Errorf("--all lacks %q", l)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		t2, ok := strings.CutPrefix(l, "keybind = ")
		if ok && !strings.Contains(t2, "super+") && !strings.HasPrefix(t2, "ctrl+shift+") && !strings.HasPrefix(t2, "ctrl+tab=") {
			t.Errorf("--all lists a key outside cmd and ctrl+shift: %q", l)
		}
	}
	// No Ghostty to ask: as --all, and said.
	t.Setenv("PATH", t.TempDir())
	code, out, errOut = nemo(t, "ghostty", "config")
	if code != 0 || !strings.Contains(errOut, "no ghostty program found") || !strings.Contains(out, "keybind = super+d=unbind") {
		t.Errorf("no ghostty: %d %q %q", code, out, errOut)
	}
	// A ghostty that fails: as --all, with its reason.
	bad := filepath.Join(t.TempDir(), "ghostty")
	writeFile(t, bad, "#!/bin/sh\necho broken >&2\nexit 1\n")
	os.Chmod(bad, 0o755)
	_, _, errOut = nemo(t, "ghostty", "config", "--ghostty", bad)
	if !strings.Contains(errOut, "broken") {
		t.Errorf("failing ghostty: %q", errOut)
	}
}
