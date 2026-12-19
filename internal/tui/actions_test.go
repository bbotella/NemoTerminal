// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"github.com/bbotella/NemoTerminal/internal/tui/config"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// fakeEnv records what actions ask for.
type fakeEnv struct {
	view    *clientcore.View
	focused string
	calls   []string // method + payload JSON
	prompts []string
	locals  []string
}

func (f *fakeEnv) Call(_ context.Context, method string, payload, _ any) error {
	b, _ := json.Marshal(payload)
	f.calls = append(f.calls, method+" "+string(b))
	return nil
}
func (f *fakeEnv) SessionID() string      { return "session:1" }
func (f *fakeEnv) View() *clientcore.View { return f.view }
func (f *fakeEnv) Focused() string        { return f.focused }
func (f *fakeEnv) Prompt(t, i string, d func(string)) {
	f.prompts = append(f.prompts, t+"|"+i)
	d("typed")
}
func (f *fakeEnv) Text(name string, _ ...string) string { return config.DefaultFormats()[name] }
func (f *fakeEnv) Templates() []clientcore.Template     { return nil }
func (f *fakeEnv) Local(n string, _ json.RawMessage) error {
	f.locals = append(f.locals, n)
	return nil
}

func run(t *testing.T, e Env, name, args string) error {
	t.Helper()
	a, ok := Find(Actions(), name)
	if !ok {
		t.Fatalf("no action %s", name)
	}
	var raw json.RawMessage
	if args != "" {
		raw = json.RawMessage(args)
	}
	return a.Run(context.Background(), e, raw)
}

func threeTabs() *clientcore.View {
	return &clientcore.View{SessionID: "session:1", ActiveWindowID: "window:b", Windows: []clientcore.ViewWindow{
		{WindowID: "window:a"},
		{WindowID: "window:b", Label: "logs", Focused: "block:2", Layers: []clientcore.ViewLayer{
			{Kind: "tiled", Layout: &clientcore.Node{BlockID: "block:1"}, Blocks: []clientcore.ViewBlock{{BlockID: "block:1", Label: "shell"}}},
			{LayerID: "layer:9", Kind: "floating", Layout: &clientcore.Node{BlockID: "block:2"}},
		}},
		{WindowID: "window:c"},
	}}
}

// covers: TUI-KEY-002 TUI-KEY-003
func TestActionTable(t *testing.T) {
	acts := Actions()
	seen := map[string]bool{}
	for _, a := range acts {
		if !strings.HasPrefix(a.Name, "ui.") || a.Title == "" || a.Description == "" || a.Category == "" || a.Run == nil {
			t.Errorf("incomplete action %+v", a)
		}
		if seen[a.Name] {
			t.Errorf("%s twice", a.Name)
		}
		seen[a.Name] = true
	}
	keys := map[string]string{}
	for _, b := range defaultBindings() {
		if !seen[b.Action] {
			t.Errorf("default binding %v names no action", b)
		}
		k := strings.Join(b.Keys, " ")
		mk := b.Mode + ":" + k
		if prev, ok := keys[mk]; ok {
			t.Errorf("%q bound to %s and %s", mk, prev, b.Action)
		}
		keys[mk] = b.Action
		if b.Mode != "" {
			if b.Mode != ScrollMode {
				t.Errorf("default %q in unknown mode %q", k, b.Mode)
			}
			continue // a mode the UI enters takes plain keys
		}
		// No prefix key: every default uses cmd or ctrl+shift, but for a
		// few that programs rarely read.
		if !strings.Contains(k, "cmd+") && !strings.HasPrefix(k, "ctrl+shift+") && !strings.HasPrefix(k, "ctrl+alt+shift+") &&
			k != "ctrl+tab" && k != "shift+pageup" {
			t.Errorf("default %q could reach a program", k)
		}
	}
	for _, k := range []string{"shift+cmd+p", "ctrl+shift+p"} {
		if keys[":"+k] != "ui.palette" {
			t.Errorf("%s is %q, want the palette", k, keys[k])
		}
	}
}

// covers: TUI-KEY-002
func TestActionRequests(t *testing.T) {
	e := &fakeEnv{view: threeTabs(), focused: "block:2"}
	for _, c := range []struct{ action, args, want string }{
		{"ui.split_right", "", `session.new_split {"anchor_id":"block:2","direction":"horizontal","focus":true,"layout":{"block":{"flavor":"com.superlogical.terminal.shell","options":{}}},"ratio":0.5,"session_id":"session:1","side":"after"}`},
		{"ui.split_up", "", `"direction":"vertical"`},
		{"ui.zoom", "", `session.zoom_block {"block_id":"block:2","session_id":"session:1","zoom":true}`},
		{"ui.goto_tab", `{"index":3}`, `session.focus_window {"session_id":"session:1","window_id":"window:c"}`},
		{"ui.move_tab_left", "", `session.move_window {"before_window_id":"window:a","session_id":"session:1","window_id":"window:b"}`},
		{"ui.move_tab_right", "", `session.move_window {"session_id":"session:1","window_id":"window:b"}`},
		{"ui.close_layer", "", `session.close_layer {"layer_id":"layer:9","session_id":"session:1"}`},
		{"ui.rename_tab", `{"label":"x"}`, `session.set_window_label {"label":"x","session_id":"session:1","window_id":"window:b"}`},
		{"ui.close_pane", "", `block.close {"block_id":"block:2","session_id":"session:1","undoable":true}`},
		{"ui.focus_left", "", `session.focus_direction {"direction":"left","session_id":"session:1"}`},
	} {
		e.calls = nil
		if err := run(t, e, c.action, c.args); err != nil {
			t.Errorf("%s: %v", c.action, err)
			continue
		}
		if len(e.calls) != 1 || !strings.Contains(e.calls[0], c.want) {
			t.Errorf("%s asked %v, want %s", c.action, e.calls, c.want)
		}
	}

	// Without a label, the rename asks for one, starting from the current.
	e.calls = nil
	run(t, e, "ui.rename_tab", "")
	if len(e.prompts) != 1 || e.prompts[0] != "Rename tab|logs" || len(e.calls) != 1 || !strings.Contains(e.calls[0], `"label":"typed"`) {
		t.Errorf("rename prompt: %v %v", e.prompts, e.calls)
	}

	// A tiled pane has no layer to close; nothing focused, nothing to split.
	e.focused = "block:1"
	if err := run(t, e, "ui.close_layer", ""); err == nil {
		t.Error("closed the layer of a tiled pane")
	}
	e.focused = ""
	if err := run(t, e, "ui.split_right", ""); err != ErrNoPane {
		t.Errorf("split with no pane: %v", err)
	}
	if err := run(t, e, "ui.goto_tab", `{"index":7}`); err == nil {
		t.Error("went to a window that does not exist")
	}
	run(t, e, "ui.detach", "")
	if len(e.locals) != 1 || e.locals[0] != "ui.detach" {
		t.Errorf("local actions %v", e.locals)
	}
}
