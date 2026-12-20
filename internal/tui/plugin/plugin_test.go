// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeHost struct {
	mu      sync.Mutex
	calls   []string
	runs    []string
	notes   []string
	changed int
	ctx     Context
	pick    func(int)
}

func (h *fakeHost) Call(_ context.Context, method string, payload, out any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, _ := json.Marshal(payload)
	h.calls = append(h.calls, method+" "+string(b))
	return json.Unmarshal([]byte(`{"ok":true}`), out)
}

func (h *fakeHost) Run(_ context.Context, action string, args json.RawMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runs = append(h.runs, action+" "+string(args))
	return nil
}

func (h *fakeHost) Notify(s string) { h.mu.Lock(); h.notes = append(h.notes, s); h.mu.Unlock() }
func (h *fakeHost) Changed()        { h.mu.Lock(); h.changed++; h.mu.Unlock() }
func (h *fakeHost) Context() Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ctx
}
func (h *fakeHost) Pick(_ string, _ []Item, done func(int)) {
	h.mu.Lock()
	h.pick = done
	h.mu.Unlock()
}

func (h *fakeHost) notesText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.notes, "\n")
}

func writeClientPlugin(t *testing.T, dir, name, kind, src string) {
	t.Helper()
	pd := filepath.Join(dir, name)
	os.MkdirAll(pd, 0o755)
	os.WriteFile(filepath.Join(pd, "plugin.json"), []byte(`{"name":"`+name+`","version":"1","kind":"`+kind+`","api":1}`), 0o644)
	if kind != "server" {
		os.WriteFile(filepath.Join(pd, "client.lua"), []byte(src), 0o644)
	} else {
		os.WriteFile(filepath.Join(pd, "server.lua"), []byte(src), 0o644)
	}
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// covers: TUI-PLUG-001, TUI-PLUG-003, TUI-PLUG-004
func TestClientPlugins(t *testing.T) {
	dir := t.TempDir()
	writeClientPlugin(t, dir, "clock", "client", `
local n = 0
ui.action{ name = "bump", title = "Bump", run = function(ctx, args)
  n = n + (args.by or 1)
  ui.state.set("n", n)
  ui.state.session().set("seen", ctx.session_id)
  ui.refresh()
end }
ui.action{ name = "boom", title = "Boom", run = function() error("bang") end }
ui.bind("ctrl+shift+b", "bump", { by = 2 })
ui.segment{ name = "count", side = "right", text = function(ctx) return { text = "n=" .. n, style = { bold = true } } end }
ui.decorate(function(ctx, tab) if tab.active then return "*" end end)
ui.finder{ name = "things", title = "Things", items = function(ctx, q) return { { text = "a" .. q, action = "bump" }, "b" } end }
ui.on("focus", function(ctx, ev) n = n + 100 end)
ui.action{ name = "panel", title = "Panel", run = function()
  ui.overlay{ title = "Hi", width = 10, height = 2,
    draw = function(ctx, size) return { "n " .. n, { { text = "x", style = { fg = "red" } } } } end,
    key = function(ctx, k) if k.key == "q" then return "close" end n = n + 1000 return true end }
end }
ui.action{ name = "ask", title = "Ask", run = function()
  ui.pick{ title = "Pick", items = { "one", "two" }, done = function(item) n = n + 10000; ui.state.set("picked", item and item.text) end }
end }
ui.action{ name = "callsrv", title = "Call", run = function()
  local r = assert(ui.call("session.list", {}))
  assert(ui.run("ui.new_tab"))
  assert(ui.run("bump", { by = 0 }))
  ui.state.set("ok", r.ok)
end }
`)
	writeClientPlugin(t, dir, "bad", "client", `ui.action{ name = "Bad Name", title = "x", run = function() end }`)
	writeClientPlugin(t, dir, "srv", "server", `-- not ours`)
	saved := map[string]json.RawMessage{"clock": json.RawMessage(`{"":{"old":1}}`)}
	h := &fakeHost{ctx: Context{SessionID: "s1", WindowID: "w1"}}
	m := Load(dir, saved, h)
	defer m.Close()
	if len(m.Diagnostics) != 1 || !strings.Contains(m.Diagnostics[0], `plugin bad is off: client.lua:1: ui.action: name "Bad Name"`) {
		t.Errorf("diagnostics %q", m.Diagnostics)
	}
	if st := m.States(); len(st) != 2 {
		t.Errorf("states %+v", st)
	}
	var names []string
	for _, a := range m.Actions() {
		names = append(names, a.Name+"/"+a.Category)
	}
	if strings.Join(names, " ") != "clock.bump/Plugins clock.boom/Plugins clock.panel/Plugins clock.ask/Plugins clock.callsrv/Plugins" {
		t.Errorf("actions %v", names)
	}
	if b := m.Bindings(); len(b) != 1 || b[0].Action != "clock.bump" || string(b[0].Args) != `{"by":2}` {
		t.Errorf("bindings %+v", b)
	}
	ctx := context.Background()
	segText := func() string {
		_, r := m.Segments()
		if len(r) == 0 {
			return ""
		}
		return r[0].Text
	}
	eventually(t, "the first segment", func() bool { return segText() == "n=0" })
	if err := m.RunAction(ctx, "clock.bump", json.RawMessage(`{"by":5}`)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the segment after bump", func() bool { return segText() == "n=5" })
	if s := string(m.Saved()["clock"]); !strings.Contains(s, `"n":5`) || !strings.Contains(s, `"old":1`) || !strings.Contains(s, `"session:s1":{"seen":"s1"}`) {
		t.Errorf("saved %s", s)
	}
	m.Event("focus", map[string]any{"block_id": "b1"})
	eventually(t, "the focus handler", func() bool { return segText() == "n=105" })
	m.SetTabs([]Tab{{WindowID: "w1", Active: true}, {WindowID: "w2"}})
	eventually(t, "the decoration", func() bool { return m.Decoration("w1") == "*" })
	if m.Decoration("w2") != "" {
		t.Errorf("w2 decorated")
	}
	items, err := m.FinderItems(ctx, "clock.things", "z")
	if err != nil || len(items) != 2 || items[0].Text != "az" || items[0].Action != "clock.bump" {
		t.Errorf("items %+v %v", items, err)
	}
	if f := m.Finders(); len(f) != 1 || f[0].Title != "Things" {
		t.Errorf("finders %v", f)
	}

	// An overlay: drawn, gets keys, closes.
	if err := m.RunAction(ctx, "clock.panel", nil); err != nil {
		t.Fatal(err)
	}
	o, ok := m.Focused()
	if !ok || o.Title != "Hi" || len(o.Lines) != 2 || o.Lines[0][0].Text != "n 105" || o.Lines[1][0].Text != "x" {
		t.Fatalf("overlay %+v", o)
	}
	m.OverlayKey(o.ID, map[string]any{"key": "a"})
	eventually(t, "the overlay redrawn", func() bool {
		ov := m.Overlays()
		return len(ov) == 1 && len(ov[0].Lines) > 0 && ov[0].Lines[0][0].Text == "n 1105"
	})
	m.OverlayKey(o.ID, map[string]any{"key": "q"})
	eventually(t, "the overlay closed", func() bool { return len(m.Overlays()) == 0 })

	// A picker.
	if err := m.RunAction(ctx, "clock.ask", nil); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	done := h.pick
	h.mu.Unlock()
	done(1)
	eventually(t, "the pick", func() bool { return strings.Contains(string(m.Saved()["clock"]), `"picked":"two"`) })

	// Calls out.
	if err := m.RunAction(ctx, "clock.callsrv", nil); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	calls, runs := strings.Join(h.calls, ";"), strings.Join(h.runs, ";")
	h.mu.Unlock()
	if calls != "session.list {}" || runs != "ui.new_tab " {
		t.Errorf("calls %q runs %q", calls, runs)
	}

	// Failing turns it off.
	for i := 0; i < FailureLimit; i++ {
		if err := m.RunAction(ctx, "clock.boom", nil); err == nil || !strings.Contains(err.Error(), "bang") {
			t.Fatalf("boom: %v", err)
		}
	}
	if err := m.RunAction(ctx, "clock.bump", nil); err == nil || !strings.Contains(err.Error(), "plugin clock is off") {
		t.Errorf("after failures: %v", err)
	}
	if !strings.Contains(h.notesText(), "plugin clock is off: it failed 3 times in a row") {
		t.Errorf("notes %q", h.notesText())
	}
	if l, r := m.Segments(); len(l)+len(r) != 0 {
		t.Errorf("segments of an off plugin: %v %v", l, r)
	}
}

// A plugin that takes too long to load is off; one that loops in an
// action is stopped by the limit.
//
// covers: TUI-PLUG-004
func TestClientPluginLimits(t *testing.T) {
	old, oldCall := LoadLimit, CallLimit
	LoadLimit, CallLimit = 200*time.Millisecond, 200*time.Millisecond
	defer func() { LoadLimit, CallLimit = old, oldCall }()
	dir := t.TempDir()
	writeClientPlugin(t, dir, "slow", "client", `while true do end`)
	writeClientPlugin(t, dir, "spin", "client", `ui.action{ name = "spin", title = "Spin", run = function() while true do end end }`)
	h := &fakeHost{}
	m := Load(dir, nil, h)
	defer m.Close()
	if len(m.Diagnostics) != 1 || !strings.Contains(m.Diagnostics[0], "plugin slow is off: client.lua did not finish loading") {
		t.Errorf("diagnostics %q", m.Diagnostics)
	}
	err := m.RunAction(context.Background(), "spin.spin", nil)
	if err == nil || !strings.Contains(err.Error(), "ran longer than") {
		t.Errorf("spin: %v", err)
	}
}
