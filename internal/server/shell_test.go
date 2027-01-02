// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// covers: TERM-SHELL-001, TERM-SPAWN-001
func TestSpawnArgs(t *testing.T) {
	sh := pathSh(t)
	no, yes := false, true
	t.Setenv("SHELL", "/bin/sh")
	cases := []struct {
		name string
		opts TerminalOptions
		path string
		argv []string
		err  string
	}{
		{"login shell", TerminalOptions{}, "/bin/sh", []string{"-sh"}, ""},
		{"plain shell", TerminalOptions{Login: &no}, "/bin/sh", []string{"sh"}, ""},
		{"other shell", TerminalOptions{Shell: "/bin/bash"}, "/bin/bash", []string{"-bash"}, ""},
		{"command", TerminalOptions{Command: []string{"echo", "hi"}}, "/bin/sh",
			[]string{"sh", "-l", "-c", "exec 'echo' 'hi'", "nemo-run"}, ""},
		{"interactive", TerminalOptions{Command: []string{"echo"}, Shell: "/bin/bash", Interactive: true}, "/bin/bash",
			[]string{"bash", "-l", "-i", "-c", "exec 'echo'", "nemo-run"}, ""},
		{"no login", TerminalOptions{Command: []string{"echo"}, Login: &no}, "/bin/sh",
			[]string{"sh", "-c", "exec 'echo'", "nemo-run"}, ""},
		{"direct", TerminalOptions{Command: []string{"sh", "-c", "x"}, Shell: "none", Login: &no}, sh,
			[]string{sh, "-c", "x"}, ""},
		{"direct login", TerminalOptions{Command: []string{"sh"}, Shell: "none", Login: &yes}, sh,
			[]string{"-sh"}, ""},
		{"missing shell path", TerminalOptions{Command: []string{"sh"}, Shell: "/nonexistent/shell"}, "",
			nil, "/nonexistent/shell"},
		{"unknown shell", TerminalOptions{Command: []string{"sh"}, Shell: "nemo-no-such-shell"}, "", nil,
			`executable "nemo-no-such-shell" not found in PATH`},
		{"unknown command", TerminalOptions{Command: []string{"nemo-no-such-cmd"}, Shell: "none"}, "", nil,
			`executable "nemo-no-such-cmd" not found in PATH`},
		{"interactive without command", TerminalOptions{Interactive: true}, "", nil, "interactive"},
		{"interactive direct", TerminalOptions{Command: []string{"sh"}, Shell: "none", Interactive: true}, "", nil, "interactive"},
	}
	for _, tc := range cases {
		path, argv, _, err := spawnArgs(tc.opts)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if real, _ := filepath.EvalSymlinks(path); path != tc.path && real != tc.path {
			t.Errorf("%s: path = %s, want %s", tc.name, path, tc.path)
		}
		if !slices.Equal(argv, tc.argv) {
			t.Errorf("%s: argv = %q, want %q", tc.name, argv, tc.argv)
		}
	}
}

// A command started through the login shell sees what the shell's login
// files set, and keeps the shell's process.
//
// covers: TERM-SHELL-001
func TestCommandThroughLoginShell(t *testing.T) {
	home := shortDir(t)
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte("export NEMO_TEST_PROFILE=read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, nil)
	c := dial(t, ts)
	probe := `echo "profile=$NEMO_TEST_PROFILE"; read x`
	opts := func(extra map[string]any) *layout {
		o := map[string]any{"command": []string{"sh", "-c", probe}, "env": map[string]string{"HOME": home}}
		for k, v := range extra {
			o[k] = v
		}
		return &layout{Block: &blockSpec{Options: o}}
	}
	cr := c.createSession("sh", opts(nil))
	direct := c.createSession("direct", opts(map[string]any{"shell": "none", "login": false}))
	wait := func(sid, bid, want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(c.capture(sid, bid), want) {
			if time.Now().After(deadline) {
				t.Fatalf("screen = %q, want %q", c.capture(sid, bid), want)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait(cr.SessionID, cr.InitialWindows[0].BlockIDs[0], "profile=read")
	wait(direct.SessionID, direct.InitialWindows[0].BlockIDs[0], "profile=")
	if got := c.capture(direct.SessionID, direct.InitialWindows[0].BlockIDs[0]); strings.Contains(got, "read") {
		t.Errorf("direct start read the profile: %q", got)
	}
	if p := c.process(cr.SessionID, cr.InitialWindows[0].BlockIDs[0]); p.Child == nil || p.Child.Argv0 != "sh" {
		t.Errorf("child = %+v, want the command in the shell's place", p.Child)
	}
	if pe := c.callErr("session.new_window", map[string]any{"session_id": cr.SessionID,
		"layout": opts(map[string]any{"interactive": true, "shell": "none"})}); pe == nil || pe.Code != "bad_request" {
		t.Errorf("interactive with shell none = %+v", pe)
	}
}

// fakeShells writes stand-ins for shells that are not POSIX: "csh" and
// "nu" fail, as the real ones do, on any argument holding the POSIX form
// "$@" and otherwise exit 9 without running anything; "fish" accepts only
// the fish form (flags, -c 'exec $argv', then the command) and runs the
// command with FAKE_FISH=1. log records every start of either.
func fakeShells(t *testing.T) (dir, log string) {
	t.Helper()
	dir = shortDir(t)
	log = filepath.Join(dir, "shell.log")
	rejecting := `#!/bin/sh
echo "$0 $*" >> "` + log + `"
for a; do case "$a" in *'$@'*) echo "Illegal variable name." >&2; exit 1 ;; esac; done
exit 9
`
	fish := `#!/bin/sh
echo "$0 $*" >> "` + log + `"
while [ $# -gt 0 ]; do
  case $1 in
  -l|-i) shift ;;
  -c) [ "$2" = 'exec $argv' ] || { echo "fake fish: bad script: $2" >&2; exit 9; }; shift 2; break ;;
  *) echo "fake fish: unexpected $1" >&2; exit 9 ;;
  esac
done
FAKE_FISH=1 exec "$@"
`
	for name, src := range map[string]string{"tcsh": rejecting, "csh": rejecting, "nu": rejecting, "fish": fish} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir, log
}

// Only shells known to take POSIX syntax get a quoted exec command; fish gets its
// own form; any other shell is not handed the command at all.
//
// covers: TERM-SHELL-001
func TestSpawnArgsShellKinds(t *testing.T) {
	sh := pathSh(t)
	dir, _ := fakeShells(t)
	csh, nu, fish := filepath.Join(dir, "csh"), filepath.Join(dir, "nu"), filepath.Join(dir, "fish")
	// A link is judged by the file it points to.
	link := filepath.Join(dir, "myshell")
	if err := os.Symlink("/bin/sh", link); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		shell string
		opts  TerminalOptions
		path  string
		argv  []string
	}{
		{"csh", csh, TerminalOptions{Command: []string{"sh", "-c", "x"}}, sh, []string{sh, "-c", "x"}},
		{"csh interactive", csh, TerminalOptions{Command: []string{"sh"}, Interactive: true}, sh, []string{sh}},
		{"nushell", nu, TerminalOptions{Command: []string{"sh"}}, sh, []string{sh}},
		{"tcsh", filepath.Join(dir, "tcsh"), TerminalOptions{Command: []string{"sh"}}, sh, []string{sh}},
		{"fish", fish, TerminalOptions{Command: []string{"echo", "a b"}}, fish,
			[]string{"fish", "-l", "-c", "exec $argv", "echo", "a b"}},
		{"fish interactive", fish, TerminalOptions{Command: []string{"echo"}, Interactive: true}, fish,
			[]string{"fish", "-l", "-i", "-c", "exec $argv", "echo"}},
		{"link to sh", link, TerminalOptions{Command: []string{"echo"}}, link,
			[]string{"myshell", "-l", "-c", "exec 'echo'", "nemo-run"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SHELL", tc.shell)
			path, argv, _, err := spawnArgs(tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if real, _ := filepath.EvalSymlinks(path); path != tc.path && real != tc.path {
				t.Errorf("path = %s, want %s", path, tc.path)
			}
			if !slices.Equal(argv, tc.argv) {
				t.Errorf("argv = %q, want %q", argv, tc.argv)
			}
		})
	}
}

// A command runs, and sees what it should, whatever the login shell is.
//
// covers: TERM-SHELL-001, TERM-SPAWN-001
func TestCommandWithNonPOSIXShell(t *testing.T) {
	dir, log := fakeShells(t)
	shells := []string{filepath.Join(dir, "csh"), filepath.Join(dir, "nu"), filepath.Join(dir, "fish")}
	for _, real := range []string{"/bin/tcsh", "/bin/csh"} {
		if _, err := os.Stat(real); err == nil {
			shells = append(shells, real)
		}
	}
	for _, shell := range shells {
		t.Run(filepath.Base(filepath.Dir(shell))+"/"+filepath.Base(shell), func(t *testing.T) {
			t.Setenv("SHELL", shell)
			ts := startServer(t, nil)
			c := dial(t, ts)
			probe := `echo "ran argc=$# fish=${FAKE_FISH-no}"; read x`
			for _, interactive := range []bool{false, true} {
				o := map[string]any{"command": []string{"sh", "-c", probe, "x", "a b"}}
				if interactive {
					o["interactive"] = true
				}
				cr := c.createSession("s", &layout{Block: &blockSpec{Options: o}})
				bid := cr.InitialWindows[0].BlockIDs[0]
				want := "ran argc=1 fish=no"
				if filepath.Base(shell) == "fish" {
					want = "ran argc=1 fish=1"
				}
				deadline := time.Now().Add(5 * time.Second)
				for !strings.Contains(c.capture(cr.SessionID, bid), want) {
					if time.Now().After(deadline) {
						t.Fatalf("interactive=%v: screen = %q, want %q", interactive, c.capture(cr.SessionID, bid), want)
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			if b, _ := os.ReadFile(log); strings.Contains(string(b), "Illegal") || strings.Contains(string(b), "/csh ") || strings.Contains(string(b), "/nu ") {
				t.Errorf("a shell that is not POSIX was given the command: %s", b)
			}
		})
	}
}

// pathSh is where PATH finds sh, which a command started directly runs: /bin/sh
// on macOS, often /usr/bin/sh on Linux, where /bin links to /usr/bin.
func pathSh(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	return sh
}

// covers: TERM-SPAWN-001
func TestLookPathIn(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"tool": 0o755, "plain": 0o644} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, path, want, err string }{
		{"./bin/tool", "", "./bin/tool", ""}, // run as given from dir: ".." follows links, $0 as typed
		{"bin/tool", "", "bin/tool", ""},
		{"tool", "/nonexistent:" + bin, filepath.Join(bin, "tool"), ""},
		{"tool", "bin", "", `executable "tool" not found in PATH "bin"`},
		{"plain", bin, "", `not found in PATH`},
		{"./bin/plain", "", "", `executable "./bin/plain" cannot be run: permission denied`},
		{"./bin", "", "", `cannot be run: is a directory`},
		{"./bin/none", "", "", `cannot be run: no such file or directory`},
	} {
		got, err := lookPathIn(tc.name, dir, tc.path)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("lookPathIn(%q, %q) = %q, %v; want error %q", tc.name, tc.path, got, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("lookPathIn(%q, %q) = %q, %v; want %q", tc.name, tc.path, got, err, tc.want)
		}
	}
}
