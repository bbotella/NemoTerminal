// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

// covers: WIN-SHELL-001, WIN-PIPE-001, WIN-OPS-001
func TestWindowsOptions(t *testing.T) {
	t.Setenv("NEMO_RUNTIME_DIR", t.TempDir())
	ep := defaultEndpoint()
	round, err := clientcore.ParseEndpoint(ep.String())
	if err != nil || round != ep || ep.Network != "npipe" {
		t.Fatalf("endpoint round trip: %v", err)
	}
	for _, bad := range []string{"npipe:////evil/pipe/foo", "npipe:////./pipe/a%2fb", "npipe:////./pipe/", `\\evil\pipe\other`} {
		if _, err := clientcore.ParseEndpoint(bad); err == nil {
			t.Error("accepted a non-local name")
		}
	}
	t.Setenv("NEMO_TEST_OPT", "one")
	vals, e := extraVariables([]string{"NEMO_TEST_OPT", "TWO=a=b"})
	if e != nil || strings.Join(vals, ",") != "NEMO_TEST_OPT=one,TWO=a=b" || passWindowsVar("CI_ACCESS_TOKEN") {
		t.Fatal("bad variable filter")
	}
	g := &globals{}
	items, e := g.splitCpArgs(t.Context(), []string{`C:\lab\file`, "D:/nemo", ":remote"})
	if e != nil || items[0].remote || items[1].remote || !items[2].remote {
		t.Fatal("drive paths were not kept local")
	}
}

// covers: WIN-OPS-001, WIN-PIPE-001, WIN-PTY-001, WIN-SHELL-001
func TestWindowsLifecycle(t *testing.T) {
	exe := os.Getenv("TEST_NEMO_EXE")
	if exe == "" {
		t.Skip("requires a standalone CLI")
	}
	dir := filepath.Join(t.TempDir(), "Nemo café")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"NEMO_SERVER", "REX_SERVER", "NEMO_SESSION", "REX_SESSION", "NEMO_BLOCK", "REX_BLOCK"} {
		t.Setenv(k, "")
	}
	t.Setenv("NEMO_RUNTIME_DIR", filepath.Join(dir, "run"))
	t.Setenv("NEMO_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("NEMO_CONFIG", filepath.Join(dir, "init.lua"))
	t.Setenv("NEMO_AUTOSTART", "0")
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("INVOCATION_ONLY", "not-for-children")
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %.600s", args, err, out)
		}
		return string(out)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, exe, "server", "stop", "--discard").Run()
	})
	var start struct{ Started bool }
	if err := json.Unmarshal([]byte(run("server", "start", "--json", "--env", "SAMPLE=approved")), &start); err != nil || !start.Started {
		t.Fatalf("first start %v: %v", start, err)
	}
	if err := json.Unmarshal([]byte(run("server", "start", "--json")), &start); err != nil || start.Started {
		t.Fatalf("duplicate start %v: %v", start, err)
	}
	if !strings.Contains(run("server", "status", "--json", "--diagnostics"), localipc.Scheme) {
		t.Fatal("missing pipe")
	}
	if !strings.Contains(run("server", "logs"), "terminal type") {
		t.Error("empty startup log")
	}
	if who := run("-S", defaultEndpoint().String(), "whoami", "--json"); !strings.Contains(who, "windows_peer") || !strings.Contains(who, "named_pipe") {
		t.Fatal("wrong identity")
	}
	run("new", "studio", "--cwd", dir, "--shell=none", "--", "cmd.exe", "/d", "/q", "/v:off")
	capture := func(session, want string) {
		t.Helper()
		end := time.Now().Add(8 * time.Second)
		var out string
		for time.Now().Before(end) {
			out = run("capture", "-s", session, "--trim")
			if strings.Contains(out, want) {
				return
			}
			time.Sleep(80 * time.Millisecond)
		}
		t.Fatalf("no %q in %.600s", want, out)
	}
	run("send", "-s", "studio", "--submit", "echo TEST-%SAMPLE%")
	capture("studio", "TEST-approved")
	run("block", "call", "-s", "studio", "resize", `{"columns":95,"rows":33,"cell_width_px":11,"cell_height_px":21}`)
	run("new", "default-shell")
	run("server", "stop")
	// Round-trip a real startup command line. The key is inert. Run
	// exactly what would start at sign-in, using our test executable.
	key := inactiveStartupKey(t)
	t.Setenv("SAMPLE", "after-signin")
	if _, err := registerSignIn(key, exe, []string{"--env", "SAMPLE"}, false); err != nil {
		t.Fatal(err)
	}
	line, _, err := signInEntry(key)
	if err != nil || line == "" {
		t.Fatal("reading startup entry", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	startup := exec.CommandContext(ctx, exe)
	startup.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	startup.WaitDelay = 2 * time.Second
	if err := startup.Run(); err != nil {
		t.Fatal("launching saved command", err)
	}
	if err := removeSignIn(key); err != nil {
		t.Fatal(err)
	}
	t.Log("started the server through its recorded sign-in command")
	out := run("ls", "--json")
	if !strings.Contains(out, "studio") || !strings.Contains(out, "default-shell") {
		t.Fatalf("restore: %.600s", out)
	}
	run("new", "after", "--cwd", dir, "--shell=none", "--", "cmd.exe", "/d", "/q", "/v:off")
	run("send", "-s", "after", "--submit", "echo TEST-%SAMPLE%")
	capture("after", "TEST-after-signin")
	run("server", "stop", "--discard")
}

// covers: WIN-OPS-001
func TestWindowsBackgroundAccount(t *testing.T) {
	if os.Getenv("TEST_CHILD_ACCOUNT") == "yes" {
		admin, e := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if e != nil {
			t.Fatal(e)
		}
		enabled, e := windows.Token(0).IsMember(admin)
		if e != nil || enabled {
			t.Fatal("background process has administrator group")
		}
		f, e := os.CreateTemp("", "nemo-restricted-")
		if e != nil {
			t.Fatal(e)
		}
		f.Close()
		if e := os.Remove(f.Name()); e != nil {
			t.Fatal(e)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsBackgroundAccount$")
	cmd.Env = append(os.Environ(), "TEST_CHILD_ACCOUNT=yes")
	cmd.Dir = t.TempDir()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if e := launchDetached(cmd); e != nil {
		t.Fatal(e)
	}
	if e := cmd.Wait(); e != nil {
		t.Fatal(e)
	}
}
