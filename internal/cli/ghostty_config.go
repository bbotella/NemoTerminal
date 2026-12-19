// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/internal/tui"
	tuiconfig "github.com/bbotella/NemoTerminal/internal/tui/config"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// newGhosttyConfigCmd prints the Ghostty configuration lines that pass the
// terminal UI's keys through to it (TUI-KEY-003).
func newGhosttyConfigCmd() *cobra.Command {
	var all bool
	var ghosttyBin string
	c := &cobra.Command{
		Use:   "config",
		Short: "Print the Ghostty lines that hand nemo attach the keys Ghostty keeps",
		Long: `Print lines for Ghostty's configuration that stop Ghostty acting on the keys
the terminal UI (nemo attach) is bound to, so those keys reach the UI.

The UI's bindings are its defaults plus client.lua. Ghostty is asked which
keys it binds now (ghostty +list-keybinds, which only prints them), and a
line is printed for each key both want. With --all, or when no Ghostty is
found, every cmd and ctrl+shift key of the UI gets a line.

Ghostty applies the lines to every window, not only to the UI's: the keys
then do nothing in a plain shell. Keep them in a file of their own and add
it with config-file, so it is easy to take out.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return ghosttyConfig(cmd.OutOrStdout(), cmd.ErrOrStderr(), clientConfigPath(), ghosttyBin, all)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "a line for every cmd and ctrl+shift key of the UI, whatever Ghostty binds")
	c.Flags().StringVar(&ghosttyBin, "ghostty", "", "the ghostty program to ask (default: on PATH, else the macOS app's)")
	return c
}

// ghosttyConfig writes the lines; cfgPath is client.lua.
func ghosttyConfig(w, errw io.Writer, cfgPath, bin string, all bool) error {
	keys, err := uiKeys(cfgPath)
	if err != nil {
		return err
	}
	var bound map[string]string // ghostty trigger -> its action
	if !all {
		if bin == "" {
			bin = findGhostty()
		}
		if bin == "" {
			fmt.Fprintln(errw, "nemo: no ghostty program found; listing every key of the UI (as --all)")
			all = true
		} else if bound, err = ghosttyBindings(bin); err != nil {
			fmt.Fprintf(errw, "nemo: asking ghostty for its keys: %v; listing every key of the UI (as --all)\n", err)
			all = true
		}
	}
	fmt.Fprintln(w, "# Hand these keys to nemo attach instead of Ghostty's own actions.")
	fmt.Fprintln(w, "# Written by nemo ghostty config; they apply to every Ghostty window.")
	n := 0
	for _, k := range keys {
		if !all && bound[k.trigger] == "" {
			continue
		}
		if !all {
			fmt.Fprintf(w, "# %s: Ghostty's %s\n", k.actions, bound[k.trigger])
		} else {
			fmt.Fprintf(w, "# %s\n", k.actions)
		}
		fmt.Fprintf(w, "keybind = %s=unbind\n", k.trigger)
		n++
	}
	if n == 0 {
		fmt.Fprintln(w, "# Ghostty binds none of the UI's keys: nothing to add.")
	}
	return nil
}

// uiKey is a key the UI is bound to, in Ghostty's notation.
type uiKey struct {
	trigger string
	actions string // the UI actions bound to it, for the comment
}

// uiKeys are the first keys of the UI's bindings outside modes that use
// cmd or ctrl+shift (or ctrl+tab), the defaults with client.lua's changes,
// sorted.
func uiKeys(cfgPath string) ([]uiKey, error) {
	binds := tui.DefaultBindings()
	if cfgPath != "" {
		cfg, err := tuiconfig.Load(cfgPath)
		if err != nil {
			return nil, err
		}
		binds = removeBindings(binds, cfg.Removals)
		binds = append(binds, cfg.Bindings...)
	}
	acts := map[string][]string{}
	for _, b := range binds {
		if b.Mode != "" || len(b.Keys) == 0 || b.Action == "" {
			continue
		}
		t, ok := ghosttyTrigger(b.Keys[0])
		if !ok || !(strings.Contains(t, "super+") || strings.Contains(t, "ctrl+shift+") || t == "ctrl+tab") {
			continue
		}
		if !slices.Contains(acts[t], b.Action) {
			acts[t] = append(acts[t], b.Action)
		}
	}
	out := make([]uiKey, 0, len(acts))
	for t, a := range acts {
		out = append(out, uiKey{trigger: t, actions: strings.Join(a, ", ")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].trigger < out[j].trigger })
	return out, nil
}

// removeBindings drops the bindings a client.lua removal takes away.
func removeBindings(binds []keymatch.Binding, rs []tuiconfig.Removal) []keymatch.Binding {
	out := binds[:0:0]
	for _, b := range binds {
		gone := false
		for _, r := range rs {
			if r.Mode == b.Mode && slices.Equal(r.Keys, b.Keys) && (r.Action == "" || r.Action == b.Action) {
				gone = true
				break
			}
		}
		if !gone {
			out = append(out, b)
		}
	}
	return out
}

// Ghostty's names for keys nemo names otherwise.
var ghosttyKeyNames = map[string]string{
	"left": "arrow_left", "right": "arrow_right", "up": "arrow_up", "down": "arrow_down",
	"pageup": "page_up", "pagedown": "page_down", "esc": "escape",
}

// ghosttyTrigger writes a nemo key (canonical: ctrl, alt, shift, cmd) as a
// Ghostty trigger (ctrl, alt, shift, super). Physical keys are left out.
func ghosttyTrigger(key string) (string, bool) {
	k, err := clientcore.NormalizeKey(key)
	if err != nil {
		return "", false
	}
	mods, name := splitKey(k)
	if len(name) > 2 && strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
		return "", false
	}
	if g, ok := ghosttyKeyNames[name]; ok {
		name = g
	}
	for i, m := range mods {
		if m == "cmd" {
			mods[i] = "super"
		}
	}
	return strings.Join(append(mods, name), "+"), true
}

// splitKey splits a canonical key into its modifiers and key; the key may
// itself be "+".
func splitKey(k string) ([]string, string) {
	if k == "+" {
		return nil, "+"
	}
	if strings.HasSuffix(k, "++") {
		return strings.Split(k[:len(k)-2], "+"), "+"
	}
	f := strings.Split(k, "+")
	return f[:len(f)-1], f[len(f)-1]
}

// Ghostty's modifier names, and the order its triggers are compared in.
var ghosttyMods = map[string]string{
	"ctrl": "ctrl", "control": "ctrl", "alt": "alt", "opt": "alt", "option": "alt",
	"shift": "shift", "super": "super", "cmd": "super", "command": "super",
}

var ghosttyModOrder = []string{"ctrl", "alt", "shift", "super"}

// parseGhosttyKeybind reads one "keybind = TRIGGER=ACTION" line of
// ghostty +list-keybinds into a trigger as ghosttyTrigger writes it.
// Sequences, and lines that are not single keys, are skipped.
func parseGhosttyKeybind(line string) (trigger, action string, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(line), "keybind")
	if !found {
		return "", "", false
	}
	rest = strings.TrimSpace(rest)
	rest, found = strings.CutPrefix(rest, "=")
	if !found {
		return "", "", false
	}
	rest = strings.TrimSpace(rest)
	// Prefixes such as global: or physical: do not change the key.
	for {
		p, r, cut := strings.Cut(rest, ":")
		if !cut || strings.ContainsAny(p, "+=>") || !slices.Contains([]string{"global", "all", "unconsumed", "performable", "physical"}, p) {
			break
		}
		rest = r
	}
	have := map[string]bool{}
	for {
		tok, r, cut := strings.Cut(rest, "+")
		m, isMod := ghosttyMods[tok]
		if !cut || !isMod {
			break
		}
		have[m] = true
		rest = r
	}
	// The key: a single character (which may be = or +), else a name up to
	// the = that starts the action.
	var key string
	if len(rest) >= 2 && (rest[0] == '=' || rest[0] == '+') && rest[1] == '=' {
		key, rest = rest[:1], rest[2:]
	} else {
		k, r, cut := strings.Cut(rest, "=")
		if !cut || k == "" || strings.Contains(k, ">") {
			return "", "", false
		}
		key, rest = k, r
	}
	key = strings.ToLower(key)
	if d, isDigit := strings.CutPrefix(key, "digit_"); isDigit {
		key = d
	}
	var parts []string
	for _, m := range ghosttyModOrder {
		if have[m] {
			parts = append(parts, m)
		}
	}
	return strings.Join(append(parts, key), "+"), strings.TrimSpace(rest), true
}

// ghosttyBindings asks bin for the bindings in effect, trigger to action;
// keys Ghostty leaves to the program (unbind, ignore) are left out.
func ghosttyBindings(bin string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, "+list-keybinds", "--plain")
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, firstLineOf(msg))
		}
		return nil, err
	}
	m := map[string]string{}
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		t, a, ok := parseGhosttyKeybind(sc.Text())
		if !ok || a == "unbind" || a == "ignore" {
			continue
		}
		if _, seen := m[t]; !seen {
			m[t] = a
		}
	}
	if len(m) == 0 {
		return nil, errors.New("it listed no key bindings")
	}
	return m, nil
}

func firstLineOf(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// ghosttyApp is where the macOS app keeps its program; tests clear it.
var ghosttyApp = "/Applications/Ghostty.app/Contents/MacOS/ghostty"

// findGhostty is the ghostty on PATH, else the macOS app's, else "".
func findGhostty() string {
	if p, err := exec.LookPath("ghostty"); err == nil {
		return p
	}
	if runtime.GOOS == "darwin" && ghosttyApp != "" {
		if fi, err := os.Stat(ghosttyApp); err == nil && !fi.IsDir() {
			return ghosttyApp
		}
	}
	return ""
}
