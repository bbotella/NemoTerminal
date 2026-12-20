// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/internal/tui/config"
	"github.com/bbotella/NemoTerminal/internal/tui/draw"
	"github.com/bbotella/NemoTerminal/internal/tui/finder"
	"github.com/bbotella/NemoTerminal/internal/tui/input"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// The client configuration, client.lua (TUI-CFG-001..004): loaded at
// start, again when the file changes and with ui.reload_config. A file
// that fails keeps the configuration before it.

// configPoll is how often the file is checked for changes.
var configPoll = time.Second

// Overrides are the client configuration's bindings and removals, above
// the server's keymap.
type Overrides struct {
	Bindings []keymatch.Binding
	Removals []config.Removal
}

// loadConfig reads the configuration at start: with an error, the
// defaults, and the error said.
func (u *UI) loadConfig() {
	u.cfg = config.Default()
	if u.o.ConfigPath == "" {
		return
	}
	u.cfgStamp = stamp(u.o.ConfigPath)
	c, err := config.Load(u.o.ConfigPath)
	if err != nil {
		u.cfg.Path = u.o.ConfigPath
		u.say(u.text("message.config_error", "error", err.Error()))
		return
	}
	u.cfg = c
	if n := len(c.Printed); n > 0 {
		u.say(c.Printed[n-1])
	}
}

// reloadConfig reads the file again, off the loop since a slow file may
// take up to the run limit, and then applies it or says why not. A load
// that a later one overtook is dropped.
func (u *UI) reloadConfig() {
	if u.o.ConfigPath == "" {
		return
	}
	u.cfgSeq++
	seq, path := u.cfgSeq, u.o.ConfigPath
	u.cfgStamp = stamp(path)
	go func() {
		c, err := config.Load(path)
		u.post(func() {
			if seq == u.cfgSeq {
				u.applyConfig(c, err)
			}
		})
	}()
}

// applyConfig puts a loaded configuration in place.
func (u *UI) applyConfig(c *config.Config, err error) {
	if err != nil {
		u.say(u.text("message.config_error", "error", err.Error()))
		return
	}
	old := u.cfg
	u.cfg = c
	u.setSnap()
	if old.Settings.Sidebar != c.Settings.Sidebar {
		u.sidebar = u.o.Sidebar && c.Settings.Sidebar
	}
	if old.Settings.Mouse != c.Settings.Mouse {
		u.setMouse(c.Settings.Mouse)
	}
	u.pacer.Interval = time.Duration(c.Settings.RefreshInterval) * time.Millisecond
	u.drawer.SetTheme(u.theme())
	if u.scroll != nil {
		u.scroll.look = u.scrollLook()
		u.scroll.dirty = true
	}
	u.reconcile()
	u.reloadPlugins()
	msg := u.text("message.config_loaded", "path", u.o.ConfigPath)
	if n := len(c.Printed); n > 0 {
		msg += " · " + c.Printed[n-1]
	}
	u.say(msg)
}

// refetchKeymap declares the bindings again, after they changed.
func (u *UI) refetchKeymap() {
	c := u.st.Conn
	if c == nil {
		return
	}
	acts, ov := u.acts, u.overrides()
	u.kmSeq++
	seq := u.kmSeq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		if km, m, err := FetchKeymap(ctx, c, acts, ov); err == nil {
			u.post(keymapMsg{km, m, seq})
		} else {
			u.post(noticeMsg("could not read the keymap: " + err.Error()))
		}
	}()
}

type fileStamp struct {
	mod  time.Time
	size int64
	ok   bool
}

func stamp(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{mod: fi.ModTime(), size: fi.Size(), ok: true}
}

// watchConfig checks the file for changes until ctx ends; a change, when
// reload_on_change is on, loads it again.
func (u *UI) watchConfig(ctx context.Context) {
	if u.o.ConfigPath == "" {
		return
	}
	path := u.o.ConfigPath
	t := time.NewTicker(configPoll)
	defer t.Stop()
	last := stamp(path)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s := stamp(path); s != last {
			last = s
			u.post(func() {
				if u.cfg.Settings.ReloadOnChange && s != u.cfgStamp {
					u.reloadConfig()
				}
			})
		}
	}
}

// text is a format of the configuration, filled from vals.
func (u *UI) text(name string, vals ...string) string {
	if u.cfg == nil {
		return config.Default().Text(name, vals...)
	}
	return u.cfg.Text(name, vals...)
}

// theme is the drawer's theme from the configuration.
func (u *UI) theme() draw.Theme {
	t := u.cfg.Theme
	b, ok := draw.BorderSets[u.cfg.Settings.Border]
	if !ok {
		b = draw.BorderSets["rounded"]
	}
	return draw.Theme{
		Border: t["border"], FocusBorder: t["focus_border"],
		TabBar: t["tab_bar"], Tab: t["tab"], TabActive: t["tab_active"], TabActivity: t["tab_activity"], TabBell: t["tab_bell"],
		Status:  t["status"],
		Sidebar: t["sidebar"], SidebarCurrent: t["sidebar_current"], SidebarSelected: t["sidebar_selected"],
		Mark: t["mark"], Message: t["message"],
		Borders: b,
	}
}

func (u *UI) finderStyle() *finder.Style {
	t := u.cfg.Theme
	return &finder.Style{Box: t["finder"], Border: t["finder_border"], Detail: t["finder_detail"], Match: t["finder_match"],
		Selected: t["finder_selected"], SelectedMatch: t["finder_selected_match"], Borders: u.theme().Borders}
}

func (u *UI) newPrompt(title, initial string) *prompt {
	return &prompt{style: u.cfg.Theme["prompt"], title: title, text: []rune(initial), fresh: initial != ""}
}

// setMouse turns the outer terminal's mouse reports on or off.
func (u *UI) setMouse(on bool) {
	if on == u.mouseOn {
		return
	}
	u.mouseOn = on
	if on {
		io.WriteString(u.o.Out, input.MouseOn)
	} else {
		io.WriteString(u.o.Out, input.MouseOff)
	}
}

// overrides are the configuration's bindings, with the prefix forms of
// the defaults when settings.prefix is set (TUI-KEY-003).
func (u *UI) overrides() Overrides {
	// The plugins' bindings, then client.lua's above them.
	o := Overrides{Bindings: append(u.plugins.Bindings(), u.cfg.Bindings...), Removals: u.cfg.Removals}
	if p := u.cfg.Settings.Prefix; p != "" {
		o.Bindings = append(prefixBindings(p, defaultBindings()), o.Bindings...)
	}
	return o
}

// prefixBindings gives each default binding of one key a form after the
// prefix: the key without cmd, or without ctrl+shift ("ctrl+shift+t" and
// "cmd+t" are prefix then "t"; "shift+cmd+p" is prefix then "shift+p").
// The prefix twice sends it to the pane.
func prefixBindings(prefix string, defaults []keymatch.Binding) []keymatch.Binding {
	out := []keymatch.Binding{{Keys: []string{prefix, prefix}, Action: "ui.send_prefix"}}
	seen := map[string]bool{prefix: true}
	for _, b := range defaults {
		if b.Mode != "" || len(b.Keys) != 1 {
			continue
		}
		k := b.Keys[0]
		switch {
		case strings.Contains(k, "cmd+"):
			k = strings.Replace(k, "cmd+", "", 1)
		case strings.HasPrefix(k, "ctrl+shift+"):
			k = strings.TrimPrefix(k, "ctrl+shift+")
		case strings.HasPrefix(k, "ctrl+alt+shift+"):
			k = "alt+" + strings.TrimPrefix(k, "ctrl+alt+shift+")
		case strings.HasPrefix(k, "ctrl+"):
			k = strings.TrimPrefix(k, "ctrl+")
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, keymatch.Binding{Keys: []string{prefix, k}, Action: b.Action, Args: b.Args})
	}
	return out
}

// sendPrefix is ui.send_prefix: the prefix key goes to the focused pane.
func (u *UI) sendPrefix() {
	p := u.panes[u.focused()]
	if p == nil || u.cfg.Settings.Prefix == "" {
		return
	}
	k, err := clientcore.ParseKey(u.cfg.Settings.Prefix)
	if err != nil {
		return
	}
	p.Input(keyenc.Encode(keyenc.Key(k)))
}

// ConfigTemplate is a client.lua listing every setting, colour, format
// and default binding, commented out (nemo config client).
func ConfigTemplate() string {
	var docs []config.ActionDoc
	for _, a := range Actions() {
		docs = append(docs, config.ActionDoc{Name: a.Name, Title: a.Title})
	}
	return config.Template(defaultBindings(), docs)
}
