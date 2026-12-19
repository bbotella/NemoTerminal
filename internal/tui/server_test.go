// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/bbotella/NemoTerminal/internal/tui/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// These tests run an in-process server; the package never imports it
// (TestArchBoundary checks the package, not its tests).

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") || k == "OSC7577_TOKEN" {
			os.Unsetenv(k)
		}
	}
	os.Exit(m.Run())
}

func testServer(t *testing.T) clientcore.Endpoint {
	t.Helper()
	return testServerWith(t, "")
}

// testServerWith starts a server whose init.lua is initLua ("" for none).
func testServerWith(t *testing.T, initLua string) clientcore.Endpoint {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	cfgPath := ""
	if initLua != "" {
		cfgPath = filepath.Join(dir, "init.lua")
		if err := os.WriteFile(cfgPath, []byte(initLua), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := server.New(server.Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"), Version: "test", ConfigPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("server did not stop")
		}
	})
	return srv.Endpoint()
}

func testDial(t *testing.T, ep clientcore.Endpoint, name string) *clientcore.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := clientcore.Dial(ctx, ep, proto.ClientInfo{Kind: "app", Platform: "test", Name: name, Version: "0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// liveEnv runs actions against a real session.
type liveEnv struct {
	c   *clientcore.Conn
	f   *clientcore.Follower
	sid string
}

func (e *liveEnv) Call(ctx context.Context, m string, p, out any) error {
	return e.c.Call(ctx, m, p, out)
}
func (e *liveEnv) SessionID() string      { return e.sid }
func (e *liveEnv) View() *clientcore.View { return e.f.State().View }
func (e *liveEnv) Focused() string {
	v := e.View()
	w, _ := v.Window(v.ActiveWindowID)
	return w.Focused
}
func (e *liveEnv) Text(name string, _ ...string) string { return config.DefaultFormats()[name] }
func (e *liveEnv) Prompt(string, string, func(string))  {}
func (e *liveEnv) Templates() []clientcore.Template     { return nil }
func (e *liveEnv) Local(string, json.RawMessage) error  { return nil }

// covers: TUI-KEY-002 TUI-KEY-003
func TestDeclaredToServer(t *testing.T) {
	ep := testServer(t)
	c := testDial(t, ep, "nemo-ui")
	ctx := context.Background()
	km, m, err := FetchKeymap(ctx, c, Actions(), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range km.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	found := false
	for _, b := range km.Bindings {
		if strings.Join(b.Keys, " ") == "ctrl+shift+p" && b.Action == "ui.palette" {
			found = true
		}
	}
	if !found {
		t.Error("the palette binding is not in the keymap")
	}
	res := m.Key(keyenc.Key{Key: "key_p", Mods: "shift+ctrl", UnshiftedCodepoint: 'p', Action: "press"})
	if res.Kind != keymatch.Perform || res.Binding.Action != "ui.palette" {
		t.Errorf("ctrl+shift+p: %+v", res)
	}

	// Another client may ask for a ui.* action, and only for those.
	other := testDial(t, ep, "other")
	err = other.Call(ctx, "client.perform", map[string]any{"client_id": c.Welcome.Client.ID, "action": "ui.nothing"}, nil)
	var pe *proto.Error
	if !errors.As(err, &pe) || pe.Code != "not_supported" {
		t.Errorf("an undeclared action: %v", err)
	}
	go func() {
		for ev := range c.Events() {
			if strings.Contains(string(ev.Payload), "client_perform_requested") {
				var e struct {
					Payload struct {
						CallID string `json:"call_id"`
						Action string `json:"action"`
					} `json:"payload"`
				}
				json.Unmarshal(ev.Payload, &e)
				c.Call(ctx, "client.reply", map[string]any{"call_id": e.Payload.CallID, "result": e.Payload.Action}, nil)
			}
		}
	}()
	var out struct {
		Result string `json:"result"`
	}
	if err := other.Call(ctx, "client.perform", map[string]any{"client_id": c.Welcome.Client.ID, "action": "ui.zoom"}, &out); err != nil || out.Result != "ui.zoom" {
		t.Errorf("ui.zoom from another client: %v %+v", err, out)
	}
}

// covers: TUI-KEY-002
func TestActionsOnServer(t *testing.T) {
	ep := testServer(t)
	c := testDial(t, ep, "nemo-ui")
	ctx := context.Background()
	var cr struct {
		SessionID string `json:"session_id"`
	}
	sleeper := map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": []string{"/bin/sleep", "60"}}}}
	if err := c.Call(ctx, "session.create", map[string]any{"label": "t", "initial_windows": []any{map[string]any{"layout": sleeper}}}, &cr); err != nil {
		t.Fatal(err)
	}
	fc := testDial(t, ep, "follower")
	f, err := clientcore.Follow(ctx, fc, cr.SessionID, clientcore.FollowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := c.Call(ctx, "session.attach", map[string]any{"session_id": cr.SessionID}, nil); err != nil {
		t.Fatal(err)
	}
	e := &liveEnv{c: c, f: f, sid: cr.SessionID}
	// Each step runs an action and waits for the view to show it.
	steps := []struct {
		action, args string
		ok           func(v *clientcore.View) bool
	}{
		{"ui.split_right", "", func(v *clientcore.View) bool {
			w, _ := v.Window(v.ActiveWindowID)
			return len(w.Tiled().Leaves(nil)) == 2
		}},
		{"ui.zoom", "", func(v *clientcore.View) bool { w, _ := v.Window(v.ActiveWindowID); return w.ZoomedBlockID != "" }},
		{"ui.zoom", "", func(v *clientcore.View) bool { w, _ := v.Window(v.ActiveWindowID); return w.ZoomedBlockID == "" }},
		{"ui.new_tab", "", func(v *clientcore.View) bool { return len(v.Windows) == 2 && v.ActiveWindowID == v.Windows[1].WindowID }},
		{"ui.goto_tab", `{"index":1}`, func(v *clientcore.View) bool { return v.ActiveWindowID == v.Windows[0].WindowID }},
		{"ui.move_tab_right", "", func(v *clientcore.View) bool { return v.ActiveWindowID == v.Windows[1].WindowID }},
		{"ui.new_float", "", func(v *clientcore.View) bool { w, _ := v.Window(v.ActiveWindowID); return len(w.Layers) == 2 }},
		{"ui.close_layer", "", func(v *clientcore.View) bool { w, _ := v.Window(v.ActiveWindowID); return len(w.Layers) == 1 }},
		{"ui.rename_tab", `{"label":"renamed"}`, func(v *clientcore.View) bool { w, _ := v.Window(v.ActiveWindowID); return w.Label == "renamed" }},
	}
	for _, s := range steps {
		if err := run(t, e, s.action, s.args); err != nil {
			t.Fatalf("%s: %v", s.action, err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for !s.ok(e.View()) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the view did not change: %+v", s.action, e.View())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
