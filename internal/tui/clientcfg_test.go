// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
)

// writeConfig writes client.lua into a new directory and returns its path.
func writeConfig(t *testing.T, src string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "client.lua")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// covers: TUI-CFG-001 TUI-CFG-002 TUI-CFG-004
func TestUIConfig(t *testing.T) {
	path := writeConfig(t, `
settings.border = "ascii"
formats.tab = "<{index}>"
formats["finder.palette"] = "Do what?"
formats["status.time"] = "T{time:%Y}"
bind["ctrl+shift+e"] = "ui.palette"
bind["ctrl+shift+h"] = false
`)
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "stty -icanon -echo; echo ready; exec cat -v")
	h.waitText("ready")
	h.waitText("<1>")
	h.waitText("T" + time.Now().Format("2006"))
	// The removed default does nothing the UI does: the key reaches cat.
	h.send(kitty('h'))
	// The new binding opens the palette, with its own title and corners.
	h.send(kitty('e'))
	h.waitText("+- Do what? ")
	if strings.Contains(h.text(), "[0/") {
		t.Error("ctrl+shift+h still opened scroll mode")
	}
}

// covers: TUI-CFG-003
func TestUIConfigReload(t *testing.T) {
	old := configPoll
	configPoll = 20 * time.Millisecond
	t.Cleanup(func() { configPoll = old })
	path := writeConfig(t, `formats.tab = "<{index}>"`)
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("<1>")
	// Saving the file loads it again.
	saveConfig(t, path, `formats.tab = "#{index}#" -- changed`)
	h.waitText("#1#")
	// A mistake is reported with its line; the configuration stays.
	saveConfig(t, path, "\nformats.tab = '{nope}'")
	h.waitText("client.lua:2:")
	if !strings.Contains(h.text(), "#1#") {
		t.Error("the configuration before the mistake was dropped")
	}
	// ui.reload_config, with the file fixed, from the palette.
	saveConfig(t, path, `settings.reload_on_change = false formats.tab = "({index})"`)
	h.waitText("(1)")
	saveConfig(t, path, `settings.reload_on_change = false formats.tab = "=={index}=="`)
	time.Sleep(10 * configPoll)
	if strings.Contains(h.text(), "==1==") {
		t.Error("reload_on_change = false still reloaded")
	}
	h.send(kitty('p'))
	h.waitText("Actions")
	h.send("reload the config\r")
	h.waitText("==1==")
}

// A file that fails at start leaves the defaults, and says why.
//
// covers: TUI-CFG-003
func TestUIConfigBadAtStart(t *testing.T) {
	path := writeConfig(t, "settings.nope = 1")
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	h.waitText(`client.lua:1: there is no setting "nope"`)
}

// covers: TUI-KEY-003
func TestUIPrefix(t *testing.T) {
	path := writeConfig(t, `settings.prefix = "ctrl+a"`)
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "stty -icanon -echo; echo ready; exec cat -v")
	h.waitText("ready")
	// The prefix twice sends it to the program.
	h.send("\x01\x01")
	h.waitText("^A")
	// The prefix then p: ctrl+shift+p, the palette.
	h.send("\x01p")
	h.waitText("Actions")
}

func TestPrefixBindings(t *testing.T) {
	got := prefixBindings("ctrl+a", []keymatch.Binding{
		{Keys: []string{"shift+cmd+p"}, Action: "ui.palette"},
		{Keys: []string{"ctrl+shift+p"}, Action: "ui.palette"},
		{Keys: []string{"cmd+t"}, Action: "ui.new_tab"},
		{Keys: []string{"ctrl+shift+t"}, Action: "ui.new_tab"},
		{Keys: []string{"ctrl+tab"}, Action: "ui.next_tab"},
		{Keys: []string{"k"}, Mode: "scroll", Action: "ui.scroll_up"},
	})
	want := []keymatch.Binding{
		{Keys: []string{"ctrl+a", "ctrl+a"}, Action: "ui.send_prefix"},
		{Keys: []string{"ctrl+a", "shift+p"}, Action: "ui.palette"},
		{Keys: []string{"ctrl+a", "p"}, Action: "ui.palette"},
		{Keys: []string{"ctrl+a", "t"}, Action: "ui.new_tab"},
		{Keys: []string{"ctrl+a", "tab"}, Action: "ui.next_tab"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

// saveConfig replaces the file at path in one step, as editors save, so the
// UI's poll never reads it half written.
func saveConfig(t *testing.T, path, src string) {
	t.Helper()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}
