// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The packaged client launches this test executable in place of SSH.
// Only recognize the two fixed entry points of the local test CLI.
// conformance separately runs the command exchange through a real sshd.
func runStdioFixture() int {
	a := os.Args[1:]
	for _, flag := range []string{"-T", "ForwardAgent=no", "BatchMode=yes", "ClearAllForwardings=yes"} {
		if !slices.Contains(a, flag) {
			return 93
		}
	}
	i := slices.Index(a, "--")
	if i < 0 || len(a) != i+5 || a[i+1] != "ssh://fixture.invalid" {
		return 94
	}
	words := a[i+2:]
	if words[0] == "sh" || words[0] != os.Getenv("TEST_STDIO_ROLE") {
		fmt.Fprintf(os.Stderr, "'%s' is not recognized as an internal or external command\n", words[0])
		return 1
	}
	if words[1] != "__internal" || words[2] != "autostart-status" && words[2] != "dial-stdio" {
		return 95
	}
	name := "TEST_NEMO_EXE"
	if words[0] == "rex" {
		name = "TEST_REX_EXE"
	}
	exe := os.Getenv(name)
	if !filepath.IsAbs(exe) {
		return 96
	}
	cmd := exec.Command(exe, words[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if cmd.Run() != nil {
		return 97
	}
	return 0
}

// covers: WIN-SSH-001, WIN-PIPE-001, DATA-HS-001
func TestPackagedStdio(t *testing.T) {
	if os.Getenv("TEST_NEMO_EXE") == "" || os.Getenv("TEST_REX_EXE") == "" {
		t.Skip("requires two isolated binaries")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prev := sshCommand
	sshCommand = self
	defer func() { sshCommand = prev }()
	for _, role := range []string{"nemo", "rex"} {
		t.Run(role, func(t *testing.T) {
			parent := "/tmp"
			if runtime.GOOS == "windows" {
				parent = ""
			}
			dir, err := os.MkdirTemp(parent, "ns-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			t.Setenv("TEST_STDIO_ROLE", role)
			for _, k := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME"} {
				t.Setenv(k, dir)
			}
			for _, k := range []string{"NEMO", "REX"} {
				t.Setenv(k+"_RUNTIME_DIR", filepath.Join(dir, "run"))
				t.Setenv(k+"_CONFIG", filepath.Join(dir, "none"))
				t.Setenv(k+"_STATE_DIR", filepath.Join(dir, "state"))
			}
			exe := os.Getenv("TEST_" + strings.ToUpper(role) + "_EXE")
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				if err := exec.CommandContext(ctx, exe, "--autostart=false", "server", "stop", "--discard").Run(); err != nil {
					t.Error("stopping isolated server", err)
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			ep := Endpoint{Network: "ssh", Address: "ssh://fixture.invalid"}
			if runtime.GOOS == "windows" {
				other := ep
				other.Socket = "/tmp/unavailable"
				if _, err := Dial(ctx, other, DefaultClientInfo("test")); err == nil {
					t.Fatal("accepted explicit Unix socket")
				}
			}
			c, err := Dial(ctx, ep, DefaultClientInfo("test"))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.endpoint.stdio == nil || c.endpoint.stdio.program != role || c.Origin() != ep {
				t.Fatal("wrong stdio transport")
			}
			type obj = map[string]any
			argv := []string{"/bin/sh", "-c", "echo ready; sleep 40"}
			if runtime.GOOS == "windows" {
				argv = []string{"cmd.exe", "/d", "/q", "/k", "echo ready"}
			}
			block := obj{"flavor": "com.superlogical.terminal.shell", "options": obj{"command": argv}}
			var opened struct {
				SID     string `json:"session_id"`
				Windows []struct {
					IDs []string `json:"block_ids"`
				} `json:"initial_windows"`
			}
			args := obj{"label": "stdio", "initial_windows": []obj{{"layout": obj{"block": block}}}}
			if err := c.Call(ctx, "session.create", args, &opened); err != nil || len(opened.Windows) != 1 || len(opened.Windows[0].IDs) != 1 {
				t.Fatal("session creation", err)
			}
			if err := c.Call(ctx, "session.attach", obj{"session_id": opened.SID}, nil); err != nil {
				t.Fatal("attach", err)
			}
			open := c.OpenTerminal
			if role == "rex" {
				open = c.OpenRexTerminal
			}
			d, err := open(ctx, opened.SID, opened.Windows[0].IDs[0])
			if err != nil {
				t.Fatal("open data", err)
			}
			defer d.Close()
			if msg, err := d.ReadRaw(ctx); err != nil || len(msg) == 0 || role == "rex" && !bytes.HasPrefix(msg, []byte("GHOSTSNP")) {
				t.Fatal("missing snapshot", err)
			}
			c.Close()
			wait, stop := context.WithTimeout(ctx, 4*time.Second)
			defer stop()
			for {
				if _, err := d.ReadRaw(wait); err != nil {
					if wait.Err() != nil {
						t.Fatal("control close left the data path alive")
					}
					break
				}
			}
			t.Log("verified discovery, control, terminal snapshot and cleanup")
		})
	}
}

// covers: WIN-SSH-001
func TestStdioSelection(t *testing.T) {
	for _, s := range []string{"'sh' is not recognized", "\"sh\" no se reconoce", "sh : The term 'sh' is not recognized", "sh: The term 'sh' is not recognized"} {
		if !missingCommand(1, s, "sh") {
			t.Errorf("command unavailable: %q", s)
		}
	}
	if missingCommand(1, "Error: missing server", "sh") || missingCommand(255, "'sh'", "sh") {
		t.Error("wrong shell fallback")
	}
	if _, err := (&stdioRoute{lifetime: t.Context(), program: "unexpected"}).dial(t.Context(), "unused"); err == nil {
		t.Fatal("arbitrary program selected")
	}
}
