// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

const testUUID = "015d3962-6f9e-45c3-92bc-c7cef5068215"

func writeFile(t *testing.T, path, src string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

// covers: CFG-CLI-001, RESUME-RULE-065
func TestConfigCheckResumeRules(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "init.lua")
	writeFile(t, p, `rex.set("resume.defaults", false)
rex.set("resume.trust.claude.dir", "~/code")
rex.set("resume.trust.nvim", { command = { "nvim", "-S", rex.match.under("~/.local/state/nvim/sessions") } })
rex.set("resume.trust.codex", { command = { "codex", "resume", rex.match.uuid }, dir = { "~/code", "/srv" } })
rex.set("resume.trust.codex.flags", {})
rex.set("resume.trust.w", { cmd = { "x" } })
rex.set("resume.trust.pi", false)
`)
	code, out, errOut := nemo(t, "config", "check", p)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	want := "path: " + p + `
exists: yes
bindings: 0
removals: 0
modes: 0
actions: 0
settings: 1
  resume.defaults = false (init.lua:1)
resume rules: 2
  codex (init.lua:4)
    command: codex resume <uuid>
    dir: ~/code, /srv
    flags: none may be given (init.lua:5)
  nvim (init.lua:3)
    command: nvim -S <path under ~/.local/state/nvim/sessions>
  not in force:
    pi removed at init.lua:7
    w left out for a mistake, see the warning for init.lua:6
    claude, copilot, crush, gemini, opencode and vibe off because resume.defaults is false at init.lua:1
plugins: 0
warning init.lua:2: setting: resume.trust.claude.dir changes a built-in rule, but resume.defaults is false (init.lua:1), which turns that rule off. To keep it, give the rule in full
warning init.lua:6: setting: resume.trust.w: unknown member "cmd" (did you mean "command"?), so this rule is ignored
`
	if out != want {
		t.Errorf("text output\n got:\n%s\nwant:\n%s", out, want)
	}

	code, out, _ = nemo(t, "config", "check", "--json", p)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var j struct {
		RemovedSettings    []map[string]any `json:"removed_settings"`
		SettingsIncomplete *bool            `json:"settings_incomplete"`
		ResumeRules        []struct {
			Name    string         `json:"name"`
			BuiltIn bool           `json:"built_in"`
			Source  string         `json:"source"`
			Rule    map[string]any `json:"rule"`
		} `json:"resume_rules"`
		Omitted     []map[string]any `json:"resume_rules_omitted"`
		Diagnostics []map[string]any `json:"diagnostics"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatal(err)
	}
	if len(j.ResumeRules) != 2 || j.ResumeRules[0].Name != "codex" || j.ResumeRules[0].Source != "init.lua:4" || j.ResumeRules[0].BuiltIn {
		t.Errorf("resume_rules %+v", j.ResumeRules)
	}
	if d, _ := json.Marshal(j.ResumeRules[0].Rule["dir"]); string(d) != `["~/code","/srv"]` {
		t.Errorf("codex dir %s", d)
	}
	if len(j.Omitted) != 8 || j.Omitted[0]["reason"] != "defaults_off" || len(j.RemovedSettings) != 1 || j.RemovedSettings[0]["key"] != "resume.trust.pi" {
		t.Errorf("omitted %v removed %v", j.Omitted, j.RemovedSettings)
	}
	if j.SettingsIncomplete == nil || *j.SettingsIncomplete || len(j.Diagnostics) != 2 {
		t.Errorf("settings_incomplete %v diagnostics %v", j.SettingsIncomplete, j.Diagnostics)
	}

	// A file that stops early still shows the rules made so far, with notes.
	writeFile(t, p, "rex.set(\"resume.trust.codex\", false)\nerror(\"boom\")\n")
	code, out, _ = nemo(t, "config", "check", p)
	if code != 1 || !strings.Contains(out, "settings: 0\n  An error stopped the file early") ||
		!strings.Contains(out, "resume rules: 7\n  The file ended early") || !strings.Contains(out, "    codex removed at init.lua:1\n") {
		t.Errorf("exit %d, output:\n%s", code, out)
	}
	_, out, _ = nemo(t, "config", "check", "--json", p)
	if !strings.Contains(out, `"settings_incomplete": true`) {
		t.Errorf("json:\n%s", out)
	}
}

// policyServer starts an in-process server with the CLI's rules policy and
// the config file at cfgPath, and returns the policy and a connection.
func policyServer(t *testing.T, cfgPath string) (*rulesPolicy, *clientcore.Conn) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	pol := newRulesPolicy()
	srv, err := server.New(server.Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"),
		ConfigPath: cfgPath, Version: "test", ResumePolicy: pol})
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
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	c, err := clientcore.Dial(dctx, srv.Endpoint(), proto.ClientInfo{Kind: "cli", Platform: "test", Name: "nemo-test", Version: "0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return pol, c
}

// codexDecision asks the policy about a saved codex command.
func codexDecision(p *rulesPolicy) server.ResumeDecision {
	return p.Recheck(server.ResumeInput{Reported: []string{"codex", "resume", testUUID}, Cwd: "/tmp", Home: "/Users/you"})
}

func reload(t *testing.T, c *clientcore.Conn) []map[string]any {
	t.Helper()
	var out struct {
		Diagnostics []map[string]any `json:"diagnostics"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, "server.config_reload", nil, &out); err != nil {
		t.Fatal(err)
	}
	return out.Diagnostics
}

// covers: RESUME-RULE-068, RESUME-RULE-031
func TestResumeRulesFollowReload(t *testing.T) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") {
			t.Setenv(k, "")
		}
	}
	if d := codexDecision(newRulesPolicy()); d.Trusted || d.UntrustedReason != "config_incomplete" {
		t.Fatalf("before any load: %+v", d)
	}

	cfg := filepath.Join(t.TempDir(), "init.lua")
	writeFile(t, cfg, `rex.set("resume.trust.codex", false)`+"\n")
	pol, c := policyServer(t, cfg)
	if d := codexDecision(pol); d.Trusted || d.UntrustedReason != "no_rule" {
		t.Fatalf("codex removed at start: %+v", d)
	}

	// A reload that runs to its end changes the decisions at once, and
	// its warnings join the reload's diagnostics.
	writeFile(t, cfg, `rex.set("resume.trust.claude.dirs", "~")`+"\n")
	diags := reload(t, c)
	if d := codexDecision(pol); !d.Trusted || d.Rule != "codex" {
		t.Fatalf("after reload: %+v", d)
	}
	if len(diags) != 1 || !strings.Contains(diags[0]["message"].(string), `unknown member "dirs"`) {
		t.Errorf("reload diagnostics %v", diags)
	}

	// A reload that fails keeps the last good rules.
	writeFile(t, cfg, "rex.set(\"resume.defaults\", false)\nerror(\"boom\")\n")
	reload(t, c)
	if d := codexDecision(pol); !d.Trusted {
		t.Fatalf("after a failed reload: %+v", d)
	}
	writeFile(t, cfg, `rex.set("resume.defaults", false)`+"\n")
	reload(t, c)
	if d := codexDecision(pol); d.Trusted || d.UntrustedReason != "no_rule" {
		t.Fatalf("after defaults off: %+v", d)
	}
}

// covers: RESUME-RULE-068, RESUME-RULE-031
func TestResumeRulesFirstLoad(t *testing.T) {
	// A file that fails from the start trusts nothing until a load works.
	cfg := filepath.Join(t.TempDir(), "init.lua")
	writeFile(t, cfg, "error(\"boom\")\n")
	pol, c := policyServer(t, cfg)
	if d := codexDecision(pol); d.Trusted || d.UntrustedReason != "config_incomplete" {
		t.Fatalf("after a failed first load: %+v", d)
	}
	writeFile(t, cfg, "-- fixed\n")
	reload(t, c)
	if d := codexDecision(pol); !d.Trusted {
		t.Fatalf("after a good reload: %+v", d)
	}

	// No config file at all means the built-in rules.
	pol2, _ := policyServer(t, filepath.Join(t.TempDir(), "missing.lua"))
	if d := codexDecision(pol2); !d.Trusted {
		t.Fatalf("without a config file: %+v", d)
	}
}

// covers: CFG-SET-002
func TestSettingBelowAValue(t *testing.T) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") {
			t.Setenv(k, "")
		}
	}
	cfg := filepath.Join(t.TempDir(), "init.lua")
	src := `rex.set("resume.trust.codex.dir", "~/code")
rex.set("resume.trust.codex.dir.x", "y")
rex.set("resume.trust.codex.env.Z", "keep")
`
	writeFile(t, cfg, src)
	const msg = `error init.lua:2: rex.set: "resume.trust.codex.dir.x" cannot be set, since "resume.trust.codex.dir" holds a string rather than a table`
	code, out, _ := nemo(t, "config", "check", cfg)
	if code != 1 || !strings.Contains(out, msg) || !strings.Contains(out, "env: keeps CODEX_HOME, Z\n      Z kept (init.lua:3)\n") {
		t.Errorf("config check: exit %d\n%s", code, out)
	}
	// The server's loads refuse the same line.
	writeFile(t, cfg, "")
	_, c := policyServer(t, cfg)
	writeFile(t, cfg, src)
	diags := reload(t, c)
	if len(diags) != 1 || !strings.Contains(msg, diags[0]["message"].(string)) {
		t.Errorf("reload diagnostics %v", diags)
	}
}

// covers: TUI-CFG-001 TUI-CFG-003
func TestConfigClient(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEMO_CONFIG_DIR", dir)
	p := filepath.Join(dir, "client.lua")
	// No file: the defaults, which check accepts.
	if code, out, errOut := nemo(t, "config", "check", "--client"); code != 0 || !strings.Contains(out, "exists: no") {
		t.Fatalf("no file: %d %q %q", code, out, errOut)
	}
	code, out, errOut := nemo(t, "config", "client")
	if code != 0 || !strings.Contains(out, "wrote "+p) {
		t.Fatalf("config client: %d %q %q", code, out, errOut)
	}
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), "-- settings.sidebar = true") || !strings.Contains(string(b), `-- bind["ctrl+shift+p"] = "ui.palette"`) {
		t.Fatalf("the file: %v\n%.400s", err, b)
	}
	// An existing file is kept without --force.
	if code, _, errOut := nemo(t, "config", "client"); code == 0 || !strings.Contains(errOut, "exists") {
		t.Errorf("over a file: %d %q", code, errOut)
	}
	if code, _, _ := nemo(t, "config", "client", "--force"); code != 0 {
		t.Error("--force")
	}
	if code, out, _ := nemo(t, "config", "client", "--print"); code != 0 || out != string(b) {
		t.Error("--print differs from the file")
	}
	if code, out, _ := nemo(t, "config", "check", "--client"); code != 0 || !strings.Contains(out, "exists: yes") {
		t.Errorf("check the template: %d %q", code, out)
	}
	// A mistake fails the check, naming the line.
	writeFile(t, p, "settings.sidebar = false\nbind['ctrl+shift+e'] = 'ui.palette'\nsettings.mouse = 3\n")
	code, out, _ = nemo(t, "config", "check", "--client", "--json")
	if code == 0 || !strings.Contains(out, `"error": "client.lua:3: settings.mouse takes true or false, not 3"`) {
		t.Errorf("a mistake: %d %s", code, out)
	}
	writeFile(t, p, "bind['ctrl+shift+e'] = 'ui.palette'\nbind['ctrl+shift+q'] = false\n")
	if code, out, _ := nemo(t, "config", "check", "--client", p); code != 0 || !strings.Contains(out, "bindings: 1\nremovals: 1") {
		t.Errorf("bindings: %d %q", code, out)
	}
	// What the file prints is listed, quoted so its control bytes stay out.
	writeFile(t, p, "print('hi', 1) print('\\27[2Jx')\n")
	if code, out, _ := nemo(t, "config", "check", "--client", p); code != 0 || !strings.Contains(out, "print: hi\\t1\nprint: \\x1b[2Jx\n") {
		t.Errorf("print: %d %q", code, out)
	}
}
