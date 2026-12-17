// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/terminfo"
)

// terminfoHome isolates a terminfo test like skillHome, with tic and an ssh
// that reads the test home's ~/.ssh/config on PATH when they exist here.
func terminfoHome(t *testing.T) (home string, haveTools bool) {
	t.Helper()
	tic, terr := exec.LookPath("tic")
	ssh, serr := exec.LookPath("ssh")
	home = skillHome(t)
	// Real ssh runs can be slow on a loaded machine.
	terminfo.SSHTimeout = 30 * time.Second
	t.Cleanup(func() { terminfo.SSHTimeout = terminfo.DefaultSSHTimeout })
	for _, k := range []string{"NEMO_TERM", "REX_TERM", "TERMINFO_DIRS"} {
		t.Setenv(k, "")
	}
	bin := os.Getenv("PATH")
	if terr != nil || serr != nil {
		return home, false
	}
	if err := os.Symlink(tic, filepath.Join(bin, "tic")); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nc=\"$HOME/.ssh/config\"\n[ -f \"$c\" ] || c=/dev/null\nexec " + ssh + " -F \"$c\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return home, true
}

// covers: TI-CLI-001, TI-SHOW-001
func TestTerminfoCommandTree(t *testing.T) {
	terminfoHome(t)
	code, out, _ := nemo(t, "terminfo")
	if code != 0 || !strings.Contains(out, "xterm-rex") {
		t.Fatalf("terminfo: %d %q", code, out)
	}
	for _, sub := range []string{"status", "setup", "remove", "show"} {
		if !strings.Contains(out, "\n  "+sub+" ") {
			t.Errorf("help does not list %s:\n%s", sub, out)
		}
	}
	if strings.Contains(out, "\n  host") {
		t.Error("host is listed, but it is not in phase 0")
	}
	_, root, _ := nemo(t, "--help")
	other := root[strings.Index(root, "Other:"):]
	if i, j := strings.Index(other, "terminfo"), strings.Index(other, "skill"); i < 0 || j < 0 || i > j {
		t.Errorf("terminfo is not listed before skill under Other:\n%s", other)
	}
	for _, args := range [][]string{{"terminfo", "bogus"}, {"terminfo", "show", "x"}, {"terminfo", "status", "x"}, {"terminfo", "setup", "--system"}} {
		if code, _, _ := nemo(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	code, out, _ = nemo(t, "terminfo", "show")
	if code != 0 || out != terminfo.Source() {
		t.Fatalf("show: %d", code)
	}
}

// covers: TI-STATUS-001, TI-STATUS-002, TI-SETUP-001, TI-REMOVE-001
func TestTerminfoCommands(t *testing.T) {
	home, ok := terminfoHome(t)
	if !ok {
		t.Skip("tic or ssh missing")
	}
	code, out, _ := nemo(t, "terminfo", "status")
	if code != 0 {
		t.Fatalf("status exit %d", code)
	}
	for _, l := range []string{
		"term: xterm-256color (",
		"entry: no xterm-rex here\n",
		"searched: " + filepath.Join(home, ".terminfo") + "\n",
		"guard: " + filepath.Join(home, ".config", "nemo", "ssh_config") + " is missing\n",
		"include: not in " + filepath.Join(home, ".ssh", "config") + "\n",
		"\nNot ready: ",
		"Fix it with: nemo terminfo setup\n",
	} {
		if !strings.Contains(out, l) {
			t.Errorf("status lacks %q:\n%s", l, out)
		}
	}
	if strings.Contains(out, "This shell runs in a pane") {
		t.Error("status claims to run in a pane")
	}

	code, out, _ = nemo(t, "terminfo", "setup", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "dry run: ") || !strings.Contains(out, "would install xterm-rex in ") {
		t.Fatalf("dry run: %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".terminfo")); err == nil {
		t.Fatal("dry run installed the entry")
	}

	code, out, _ = nemo(t, "terminfo", "setup")
	want := []string{
		"installed xterm-rex in " + filepath.Join(home, ".terminfo"),
		"wrote the ssh guard " + filepath.Join(home, ".config", "nemo", "ssh_config"),
		"put the Include line first in " + filepath.Join(home, ".ssh", "config"),
		"checked: hosts without the entry are told xterm-256color",
	}
	if code != 0 || out != strings.Join(want, "\n")+"\n" {
		t.Fatalf("setup: %d\n%s", code, out)
	}

	code, out, _ = nemo(t, "terminfo", "setup", "--json")
	var res terminfo.Result
	if err := json.Unmarshal([]byte(out), &res); code != 0 || err != nil {
		t.Fatalf("setup --json: %d %v\n%s", code, err, out)
	}
	if res.Entry.Status != "already installed" || res.Guard.Status != "already current" || res.Include.Status != "already first" || !res.Verification.DowngradeInEffect {
		t.Errorf("second setup: %s", out)
	}

	t.Setenv("REX_TERM", "screen-256color")
	code, out, _ = nemo(t, "terminfo", "status")
	if code != 0 || !strings.HasPrefix(out, "term: xterm-rex (") || !strings.Contains(out, "\nREX_TERM: screen-256color (") || !strings.Contains(out, "\nReady, but REX_TERM") {
		t.Errorf("status with REX_TERM:\n%s", out)
	}
	code, out, _ = nemo(t, "terminfo", "status", "--json")
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); code != 0 || err != nil {
		t.Fatalf("status --json: %v\n%s", err, out)
	}
	for k, v := range map[string]any{"term": "screen-256color", "auto_term": "xterm-rex", "mode": "screen-256color",
		"guard": "active", "guard_file_state": "current", "include_line": "already first", "downgrade_in_effect": true} {
		if rep[k] != v {
			t.Errorf("status --json %s = %v, want %v", k, rep[k], v)
		}
	}
	t.Setenv("REX_TERM", "")
	t.Setenv("NEMO_BLOCK", "block:x")
	t.Setenv("TERM", "xterm-rex")
	if _, out, _ = nemo(t, "terminfo", "status"); !strings.Contains(out, "This shell runs in a pane, which was given TERM=xterm-rex.") {
		t.Errorf("status in a pane:\n%s", out)
	}

	code, out, _ = nemo(t, "terminfo", "remove")
	want = []string{
		"took the Include line out of " + filepath.Join(home, ".ssh", "config"),
		"deleted the ssh guard " + filepath.Join(home, ".config", "nemo", "ssh_config"),
		"kept the xterm-rex entry, which running shells may still use",
	}
	if code != 0 || out != strings.Join(want, "\n")+"\n" {
		t.Fatalf("remove: %d\n%s", code, out)
	}
	code, out, _ = nemo(t, "terminfo", "remove", "--json")
	if err := json.Unmarshal([]byte(out), &res); code != 0 || err != nil || res.Guard.Status != "absent" || res.Include.Status != "absent" {
		t.Errorf("second remove: %d %s", code, out)
	}
}

// covers: TI-SETUP-004
func TestTerminfoSetupFailure(t *testing.T) {
	home, ok := terminfoHome(t)
	if !ok {
		t.Skip("tic or ssh missing")
	}
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("SetEnv TERM=vt100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The Include line goes on top, so the user's own SetEnv no longer wins.
	if code, out, errs := nemo(t, "terminfo", "setup"); code != 0 {
		t.Fatalf("setup: %d\n%s%s", code, out, errs)
	}
	cfg := filepath.Join(home, ".ssh", "config")
	b, _ := os.ReadFile(cfg)
	if err := os.WriteFile(cfg, []byte("SetEnv TERM=vt100\n"+strings.Replace(string(b), "SetEnv TERM=vt100\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := nemo(t, "terminfo", "setup")
	if code != exitFailure || !strings.Contains(out, "below other settings; put it first") || !strings.Contains(errs, "SetEnv") {
		t.Fatalf("setup with the Include line below a SetEnv: %d\n%s%s", code, out, errs)
	}
}

// covers: TI-SETUP-005, TI-REMOVE-002, TI-STATUS-001
func TestTerminfoOtherEntry(t *testing.T) {
	home, ok := terminfoHome(t)
	if !ok {
		t.Skip("tic or ssh missing")
	}
	// A made-up entry under nemo's name stands for another program's.
	src := filepath.Join(t.TempDir(), "other.ti")
	if err := os.WriteFile(src, []byte("xterm-rex|made-up entry of another program,\n\tam, cols#80, smkx=\\E[?1h\\E=,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(os.Getenv("PATH"), "tic"), "-x", "-o", filepath.Join(home, ".terminfo"), src)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TERMINFO="}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tic: %v %s", err, out)
	}
	code, out, _ := nemo(t, "terminfo", "status")
	if code != 0 || !strings.HasPrefix(out, "term: xterm-256color (") || !strings.Contains(out, "a different xterm-rex that nemo did not write") ||
		!strings.Contains(out, "\nNot ready: a different xterm-rex") || !strings.Contains(out, "Fix it with: nemo terminfo setup --force") {
		t.Errorf("status:\n%s", out)
	}
	code, out, _ = nemo(t, "terminfo", "setup")
	if code != 0 || !strings.HasPrefix(out, "kept ") || !strings.Contains(out, "--force replaces it\n") || !strings.Contains(out, "wrote the ssh guard") {
		t.Errorf("setup: %d\n%s", code, out)
	}
	code, out, _ = nemo(t, "terminfo", "setup", "--force")
	if code != 0 || !strings.HasPrefix(out, "saved the other entry as ") || !strings.Contains(out, "\ninstalled xterm-rex in ") {
		t.Errorf("setup --force: %d\n%s", code, out)
	}
	code, out, _ = nemo(t, "terminfo", "remove")
	if code != 0 || !strings.Contains(out, "put back the entry setup --force had replaced: ") || strings.Contains(out, "kept the xterm-rex entry") {
		t.Errorf("remove: %d\n%s", code, out)
	}
	code, out, _ = nemo(t, "terminfo", "status", "--json")
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); code != 0 || err != nil || rep["entry_owner"] != "other" || rep["term"] != "xterm-256color" {
		t.Errorf("status --json after remove: %v\n%s", err, out)
	}
}
