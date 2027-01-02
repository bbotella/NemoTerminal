// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package conformance runs the executable scenarios of spec/behavior
// (validation.md L3/L4) against one of four set-ups, chosen with NEMO_IMPL:
//
//	nemo     nemo server + nemo CLI (default; what CI runs)
//	rex      reference Rex server + rex CLI; with -record, writes the goldens
//	rex-cli  nemo server + reference rex CLI (cross-testing, validation §2a)
//	nemo-cli reference Rex server + nemo CLI
//
// Scenarios use `cli ARGS...` instead of naming a binary, and `golden NAME`
// to compare the last command's normalised stdout with
// testdata/golden/<scenario>/<NAME>.txt (`golden -lines N NAME` compares
// only its first N lines). `stdoutvar NAME` keeps the first line of the last
// stdout in $NAME. $NEMO_TEST_CLI names the CLI binary, for scenarios that
// run it in the background with `exec $NEMO_TEST_CLI -S $NEMO_TEST_SOCK ... &NAME&`.
//
// `until DURATION REGEX cli ARGS...` repeats a CLI command until its stdout
// matches, instead of sleeping a fixed time.
//
// `[impl:NAME]` is true when NEMO_IMPL is NAME (nemo, rex, rex-cli or nemo-cli).
//
// `ctl` drives raw control connections, for what no CLI command does (see
// ctl_test.go): `ctl open NAME [CLIENT]`, `ctl resume NAME FROM [CLIENT]`,
// `ctl call NAME METHOD [PAYLOAD]` (`ctl try` accepts success or failure), `ctl send NAME METHOD [PAYLOAD]` then `ctl recv NAME`, `ctl wait NAME TYPE [FIELD]`, `ctl events NAME TYPE...`, `ctl drop NAME`
// and `ctl close NAME`. `data` opens and reads data connections with tickets a
// ctl connection asks for (see data_test.go).
package conformance

import (
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/difftest"
	"github.com/rogpeppe/go-internal/testscript"
)

var record = flag.Bool("record", false, "with NEMO_IMPL=rex, write goldens from the reference Rex")

var packaged = flag.String("nemo-bin", "", "test this packaged nemo executable instead of building it")
var nemoBin string

func TestMain(m *testing.M) {
	flag.Parse()
	if *packaged != "" {
		path, err := filepath.Abs(*packaged)
		if err != nil {
			panic(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			panic(err)
		}
		if !st.Mode().IsRegular() || runtime.GOOS != "windows" && st.Mode().Perm()&0111 == 0 {
			panic("not an executable: " + path)
		}
		nemoBin = path
		os.Exit(m.Run())
	}

	dir, err := os.MkdirTemp("", "nemo-conf-")
	if err != nil {
		panic(err)
	}
	nemoBin = filepath.Join(dir, "nemo")
	if runtime.GOOS == "windows" {
		nemoBin += ".exe"
	}
	build := exec.Command("go", append(append([]string{"build"}, nemoBuildFlags...), "-o", nemoBin, "../cmd/nemo")...)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		panic("building nemo: " + err.Error())
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func impl() string {
	if v := os.Getenv("NEMO_IMPL"); v != "" {
		return v
	}
	return "nemo"
}

// binaries returns the server and CLI binaries for the selected set-up.
func binaries(t *testing.T) (server, cli string) {
	switch impl() {
	case "nemo":
		return nemoBin, nemoBin
	case "rex":
		checkReferenceRex(t)
		return "rex", "rex"
	case "nemo-cli":
		checkReferenceRex(t)
		return "rex", nemoBin
	case "rex-cli":
		checkReferenceRex(t)
		return nemoBin, "rex"
	}
	t.Fatalf("unknown NEMO_IMPL %q", impl())
	return
}

// checkReferenceRex skips unless the installed rex is the pinned version.
func checkReferenceRex(t *testing.T) {
	want, err := os.ReadFile("../testdata/rex/VERSION")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("rex", "version")
	cmd.Env = difftest.CleanEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		t.Skip("reference rex not installed")
	}
	if first(string(out)) != first(string(want)) {
		t.Fatalf("installed %q is not the pinned %q: re-baseline first (validation.md §1)", first(string(out)), first(string(want)))
	}
}

func first(s string) string { return strings.SplitN(strings.TrimSpace(s), "\n", 2)[0] }

type scriptState struct {
	sock string
	norm *difftest.Normalizer
	srv  *exec.Cmd
}

func TestScenarios(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("phase 0 is Unix only")
	}
	serverBin, cliBin := binaries(t)
	var mu sync.Mutex
	states := map[string]*scriptState{}
	ctls := newCtlSet()
	testscript.Run(t, testscript.Params{
		Dir:                 "../spec/behavior",
		RequireExplicitExec: true,
		// [impl:NAME] holds when NEMO_IMPL selects NAME, so a scenario can
		// skip the set-ups that cannot run it, such as features only the
		// reference's documentation describes ([impl:rex] skip).
		Condition: func(cond string) (bool, error) {
			if cond == "nemoclient" {
				return cliBin == nemoBin, nil
			}
			if cond == "refserver" {
				return serverBin == "rex", nil
			}
			if name, ok := strings.CutPrefix(cond, "impl:"); ok {
				return impl() == name, nil
			}
			// [nativesnapshot] holds when the server under test can serve
			// rex.data.terminal.v1: the reference, or a nemo built with
			// libghostty-vt (DATA-TERM-001, DEV-005).
			// [sshd] holds when a private sshd can run here (sshd_test.go).
			if cond == "sshd" {
				return haveSSHD(), nil
			}
			if cond == "nativesnapshot" {
				return serverBin == "rex" || len(nemoBuildFlags) > 0, nil
			}
			// [kittykeys] holds when the server encodes keys with the
			// kitty keyboard protocol: the reference, or a nemo built
			// with libghostty-vt (TERM-KEY-001).
			if cond == "kittykeys" {
				return serverBin == "rex" || len(nemoBuildFlags) > 0, nil
			}
			return false, fmt.Errorf("unknown condition %q", cond)
		},
		Setup: func(env *testscript.Env) error {
			// Unix sockets have a ~104-byte path limit, so use a short dir.
			sockDir, err := os.MkdirTemp("/tmp", "nc-")
			if err != nil {
				return err
			}
			env.Defer(func() { os.RemoveAll(sockDir) })
			st := &scriptState{sock: filepath.Join(sockDir, "s.sock"), norm: difftest.New()}
			if err := difftest.CheckIsolated(st.sock); err != nil {
				return err
			}
			home := filepath.Join(env.WorkDir, "home")
			if err := os.MkdirAll(home, 0o700); err != nil {
				return err
			}
			vars := difftest.CleanEnv(env.Vars)
			vars = append(vars, "HOME="+home, "SHELL=/bin/sh", "PS1=$ ", "ENV=", "LANG=C.UTF-8", "TERM=xterm-256color")
			env.Vars = vars
			srv := exec.Command(serverBin, "server", "run", "--listen", "unix://"+st.sock,
				"--state-dir", filepath.Join(env.WorkDir, "state"), "--config", filepath.Join(env.WorkDir, "init.lua"), "--restore=false")
			// The server's runtime directory holds its agent links
			// (FWD-AGENT-001): short enough for sockets, and never the
			// account's own.
			srv.Env = append(append([]string(nil), vars...), "NEMO_RUNTIME_DIR="+filepath.Join(sockDir, "r"), "REX_RUNTIME_DIR="+filepath.Join(sockDir, "r"))
			srv.Dir = home
			logf, _ := os.Create(filepath.Join(sockDir, "server.log"))
			srv.Stdout, srv.Stderr = logf, logf
			if err := srv.Start(); err != nil {
				return err
			}
			st.srv = srv
			env.Defer(func() {
				_ = srv.Process.Signal(os.Interrupt)
				done := make(chan struct{})
				go func() { srv.Wait(); close(done) }()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					srv.Process.Kill()
				}
				logf.Close()
			})
			if err := waitSocket(st.sock); err != nil {
				return err
			}
			st.norm.Replace[env.WorkDir] = "$WORK"
			st.norm.Replace[sockDir] = "$SOCKDIR"
			if u := os.Getenv("USER"); u != "" {
				st.norm.Replace[" acting as "+u] = " acting as $USER"
			}
			// The user's ids, the platform and the name of a process
			// started as sh differ between machines.
			st.norm.Replace[fmt.Sprintf("uid %d over ", os.Getuid())] = "uid $UID over "
			st.norm.Replace[fmt.Sprintf(`"display": "uid %d"`, os.Getuid())] = `"display": "uid $UID"`
			st.norm.Replace[fmt.Sprintf(`"uid": %d,`, os.Getuid())] = `"uid": $UID,`
			st.norm.Replace[fmt.Sprintf(`"gid": %d,`, os.Getgid())] = `"gid": $GID,`
			for _, p := range []string{"macos", "linux"} {
				st.norm.Replace[`"platform": "`+p+`"`] = `"platform": "$PLATFORM"`
			}
			// Normalize the executable behind /bin/sh. Linux may point
			// it at dash or a different interpreter.
			shNames := []string{"sh"}
			if runtime.GOOS == "darwin" {
				shNames = []string{"bash"}
			} else if runtime.GOOS == "linux" {
				if sh, e := filepath.EvalSymlinks("/bin/sh"); e == nil {
					shNames = []string{filepath.Base(sh)}
				}
				// An unnamed peer has address "@" on Linux. Check it in
				// the scenario before comparing a portable session layout.
				st.norm.Replace["        \"remote_addr\": \"@\",\n"] = ""
			}
			for _, sh := range shNames {
				st.norm.Replace[`"name":"`+sh+`"}`] = `"name":"$SH"}`
			}
			mu.Lock()
			states[env.WorkDir] = st
			mu.Unlock()
			env.Defer(func() { ctls.closeAll(env.WorkDir) })
			env.Setenv("NEMO_TEST_SOCK", st.sock)
			// SHORT is a directory with a path short enough for sockets.
			env.Setenv("SHORT", sockDir)
			// A scenario that starts this machine's own server under
			// $SHORT/own and fails before stopping it leaves nothing behind.
			own := filepath.Join(sockDir, "own")
			ownEnv := append(difftest.CleanEnv(env.Vars), "NEMO_RUNTIME_DIR="+own, "REX_RUNTIME_DIR="+own)
			env.Defer(func() { stopLeftover(cliBin, own, ownEnv) })
			env.Setenv("NEMO_TEST_CLI", cliBin)
			env.Setenv("NEMO_TEST_SERVER", serverBin)
			return nil
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			// cli runs the selected CLI against the scenario's server.
			"cli": func(ts *testscript.TestScript, neg bool, args []string) {
				sock := ts.Getenv("NEMO_TEST_SOCK")
				err := ts.Exec(cliBin, append([]string{"-S", sock}, args...)...)
				if neg {
					if err == nil {
						ts.Fatalf("unexpected success")
					}
					return
				}
				ts.Check(err)
			},
			// ctl drives raw control connections (ctl_test.go).
			"ctl": ctls.cmd,
			// sshd starts a far machine reached over ssh (sshd_test.go).
			"sshd": sshdCmd(serverBin),
			// data opens and reads data connections (data_test.go).
			"tcp":  tcpCmd,
			"data": dataCmd(ctls),
			// until DURATION REGEX cli ARGS... runs the CLI command until
			// its stdout matches REGEX, for at most DURATION; the last
			// stdout stays. It replaces fixed sleeps before reading what a
			// program has printed.
			"until": func(ts *testscript.TestScript, neg bool, args []string) {
				if len(args) < 4 || args[2] != "cli" {
					ts.Fatalf("usage: until DURATION REGEX cli ARGS...")
				}
				d, err := time.ParseDuration(args[0])
				ts.Check(err)
				re, err := regexp.Compile("(?m)" + args[1])
				ts.Check(err)
				sock := ts.Getenv("NEMO_TEST_SOCK")
				deadline := time.Now().Add(d)
				for {
					err := ts.Exec(cliBin, append([]string{"-S", sock}, args[3:]...)...)
					if err == nil && re.MatchString(ts.ReadFile("stdout")) {
						if neg {
							ts.Fatalf("unexpected match")
						}
						return
					}
					if time.Now().After(deadline) {
						if neg {
							return
						}
						ts.Fatalf("no match for %q within %v", args[1], d)
					}
					time.Sleep(100 * time.Millisecond)
				}
			},
			// sleep DURATION pauses the script.
			"sleep": func(ts *testscript.TestScript, neg bool, args []string) {
				if len(args) != 1 {
					ts.Fatalf("usage: sleep DURATION")
				}
				d, err := time.ParseDuration(args[0])
				ts.Check(err)
				time.Sleep(d)
			},
			// stdoutvar NAME sets NAME to the first line of the last stdout,
			// so that later commands can use an ID printed earlier.
			"stdoutvar": func(ts *testscript.TestScript, neg bool, args []string) {
				// stdoutvar NAME REGEXP sets NAME to the first submatch of
				// REGEXP in the whole of stdout instead.
				switch len(args) {
				case 1:
					line, _, _ := strings.Cut(ts.ReadFile("stdout"), "\n")
					ts.Setenv(args[0], strings.TrimSpace(line))
				case 2:
					m := regexp.MustCompile(args[1]).FindStringSubmatch(ts.ReadFile("stdout"))
					if len(m) < 2 {
						ts.Fatalf("stdoutvar: %s does not match stdout", args[1])
					}
					ts.Setenv(args[0], m[1])
				default:
					ts.Fatalf("usage: stdoutvar NAME [REGEXP]")
				}
			},
			// golden compares the last stdout, normalised, with the golden
			// file; with -lines N only its first N lines.
			"golden": func(ts *testscript.TestScript, neg bool, args []string) {
				lines := -1
				if len(args) == 3 && args[0] == "-lines" {
					n, err := strconv.Atoi(args[1])
					ts.Check(err)
					lines, args = n, args[2:]
				}
				if len(args) != 1 {
					ts.Fatalf("usage: golden [-lines N] NAME")
				}
				mu.Lock()
				st := states[ts.Getenv("WORK")]
				mu.Unlock()
				out := ts.ReadFile("stdout")
				if lines >= 0 {
					parts := strings.SplitAfter(out, "\n")
					if len(parts) > lines {
						parts = parts[:lines]
					}
					out = strings.Join(parts, "")
				}
				got := st.norm.Normalize(out)
				name := scenarioName(ts)
				path := filepath.Join("testdata", "golden", name, args[0]+".txt")
				if impl() == "rex" && *record {
					ts.Check(os.MkdirAll(filepath.Dir(path), 0o755))
					ts.Check(os.WriteFile(path, []byte(got), 0o644))
					return
				}
				want, err := os.ReadFile(path)
				if err != nil {
					ts.Fatalf("no golden %s (record it with NEMO_IMPL=rex go test -record)", path)
				}
				if string(want) != got {
					ts.Fatalf("output differs from the reference (%s):\n--- want\n%s\n--- got\n%s", path, want, got)
				}
			},
		},
	})
}

// scenarioName recovers the script's file name from its work directory
// ("script-<name>").
func scenarioName(ts *testscript.TestScript) string {
	base := filepath.Base(ts.Getenv("WORK"))
	return strings.TrimPrefix(base, "script-")
}

// waitSocket waits until the server accepts connections at path: a socket
// file that exists may not be listened on yet.
func waitSocket(path string) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("no server accepted connections at %s", path)
}
