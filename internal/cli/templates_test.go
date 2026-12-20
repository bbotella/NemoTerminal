// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
)

// nemo new --template makes a session from a server or client.lua
// template; with no session on the server, nemo attach starts from the
// default one.
//
// covers: TUI-TPL-002
func TestNewFromTemplate(t *testing.T) {
	_, c := ghosttyServerWith(t, func(dir string, cfg *server.Config) {
		cfg.ConfigPath = filepath.Join(dir, "init.lua")
		src := `rex.template{ name = "srv", label = "s-{who}", args = { "who" }, layout = { command = { "sleep", "60" } } }
rex.template{ name = "default", label = "from-default", windows = { { split = "right", { command = { "sleep", "60" } }, { command = { "sleep", "60" } } } } }
`
		if err := os.WriteFile(cfg.ConfigPath, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	cdir := t.TempDir()
	t.Setenv("NEMO_CONFIG_DIR", cdir)
	writeFile(t, filepath.Join(cdir, "client.lua"), `ui.template{ name = "mine", windows = { { label = "a", layout = { command = { "sleep", "60" } } } } }`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// With no session at all, the default template.
	sid, err := uiSession(ctx, c, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var sl struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	ghCall(t, c, "session.list", nil, &sl)
	if len(sl.Sessions) != 1 || sl.Sessions[0].SessionID != sid || sl.Sessions[0].Label != "from-default" {
		t.Fatalf("the default: %+v", sl.Sessions)
	}

	var out bytes.Buffer
	if err := newFromTemplate(ctx, &out, c, "srv", []string{"who=me"}, "", false); err != nil {
		t.Fatal(err)
	}
	if err := newFromTemplate(ctx, &out, c, "mine", nil, "named", false); err != nil {
		t.Fatal(err)
	}
	ghCall(t, c, "session.list", nil, &sl)
	var labels []string
	for _, s := range sl.Sessions {
		labels = append(labels, s.Label)
	}
	if strings.Join(labels, " ") != "from-default s-me named" {
		t.Errorf("labels %q", labels)
	}
	if n := strings.Count(out.String(), "session:"); n != 2 {
		t.Errorf("printed %q", out.String())
	}
	for _, c2 := range []struct {
		name string
		args []string
		want string
	}{
		{"srv", nil, "needs the argument who: give it with --arg who=VALUE"},
		{"srv", []string{"who"}, `must be written KEY=VALUE`},
		{"srv", []string{"who=a", "x=b"}, "takes no argument x"},
		{"nope", nil, "no template \"nope\" (there are: default, mine, srv)"},
	} {
		if err := newFromTemplate(ctx, &out, c, c2.name, c2.args, "", false); err == nil || !strings.Contains(err.Error(), c2.want) {
			t.Errorf("%s %v: %v, want %q", c2.name, c2.args, err, c2.want)
		}
	}
	// Flags that do not go with it are refused before any connection.
	if code, _, errOut := nemo(t, "new", "--template", "srv", "--", "sh"); code != exitUsage || !strings.Contains(errOut, "give no command") {
		t.Errorf("with a command: %d %q", code, errOut)
	}
	if code, _, errOut := nemo(t, "new", "--arg", "a=b"); code != exitUsage || !strings.Contains(errOut, "--arg goes with --template") {
		t.Errorf("--arg alone: %d %q", code, errOut)
	}
}

// config check runs the server plugins next to init.lua and lists them,
// a plugin that fails to load being an error.
//
// covers: TUI-PLUG-004
func TestConfigCheckPlugins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "init.lua")
	writeFile(t, path, "-- empty\n")
	for name, src := range map[string]string{"good": `rex.action{ name = "go", title = "Go", run = function() end }`, "bad": `nope nope`} {
		pd := filepath.Join(dir, "plugins", name)
		os.MkdirAll(pd, 0o755)
		writeFile(t, filepath.Join(pd, "plugin.json"), `{"name":"`+name+`","version":"2.0","kind":"server","api":1}`)
		writeFile(t, filepath.Join(pd, "server.lua"), src)
	}
	code, out, _ := nemo(t, "config", "check", path)
	if code == 0 || !strings.Contains(out, "plugins: 2\n  bad 2.0: off: plugins/bad/server.lua") || !strings.Contains(out, "  good 2.0: on\n") || !strings.Contains(out, "actions: 1\n") {
		t.Errorf("%d\n%s", code, out)
	}
}

// config check --client lists the client plugins next to client.lua.
//
// covers: TUI-PLUG-004
func TestConfigCheckClientPlugins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client.lua")
	writeFile(t, path, "-- empty\n")
	for name, src := range map[string]string{"fine": `ui.action{ name = "a", title = "A", run = function() end }`, "broken": `ui.nope()`} {
		pd := filepath.Join(dir, "plugins", name)
		os.MkdirAll(pd, 0o755)
		writeFile(t, filepath.Join(pd, "plugin.json"), `{"name":"`+name+`","version":"1","kind":"client","api":1}`)
		writeFile(t, filepath.Join(pd, "client.lua"), src)
	}
	code, out, _ := nemo(t, "config", "check", "--client", path)
	if code == 0 || !strings.Contains(out, "plugins: 2\n  broken 1: off: client.lua:1:") || !strings.Contains(out, "  fine 1: on\n") {
		t.Errorf("%d\n%s", code, out)
	}
}
