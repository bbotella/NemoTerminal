// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// init.lua's templates are listed by nemo.template.list, and an action
// can open one with rex.template.new_session.
//
// covers: TUI-TPL-001, TUI-TPL-002
func TestTemplates(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "init.lua")
	src := `
rex.template{ name = "pair", description = "Two shells", args = { msg = "hi" },
  label = "pair-{msg}",
  windows = { { label = "main", layout = { split = "right", { command = { "sleep", "60" }, label = "left" }, { command = { "sleep", "60" } } } } } }
rex.template{ name = "bad", layout = { split = "sideways", {}, {} } }
rex.action{ name = "open_pair", title = "Open pair", run = function(ctx, args)
  return assert(rex.template.new_session("pair", { msg = args.msg }))
end }
`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, func(c *Config) { c.ConfigPath = path })
	c := dial(t, ts)
	var list struct {
		Templates []clientcore.Template `json:"templates"`
	}
	c.call("nemo.template.list", nil, &list)
	if len(list.Templates) != 1 || list.Templates[0].Name != "pair" || list.Templates[0].Source != "server" ||
		!list.Templates[0].Session || list.Templates[0].Args[0].Default != "hi" {
		t.Fatalf("templates %+v", list.Templates)
	}
	var reply struct {
		Result string `json:"result"`
	}
	c.call("client.action", map[string]any{"action": "open_pair", "args": map[string]any{"msg": "yo"}}, &reply)
	if !strings.HasPrefix(reply.Result, "session:") {
		t.Fatalf("action result %q", reply.Result)
	}
	var sl struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	c.call("session.list", nil, &sl)
	if len(sl.Sessions) != 1 || sl.Sessions[0].Label != "pair-yo" {
		t.Fatalf("sessions %+v", sl.Sessions)
	}
	var bl struct {
		Blocks []struct {
			Label string `json:"label"`
		} `json:"blocks"`
	}
	c.attach(reply.Result)
	c.call("session.list_blocks", map[string]any{"session_id": reply.Result}, &bl)
	if len(bl.Blocks) != 2 || bl.Blocks[0].Label != "left" {
		t.Errorf("blocks %+v", bl.Blocks)
	}
}
