// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

func findCmd(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	c, _, err := root.Find(path)
	if err != nil || c.Name() != path[len(path)-1] {
		t.Fatalf("command %v not found: %v", path, err)
	}
	return c
}

// covers: CLI-CONN-001
func TestNoServerMessage(t *testing.T) {
	clearNemoEnv(t)
	home := tmpShort(t)
	t.Setenv("HOME", home)
	t.Setenv("NEMO_RUNTIME_DIR", filepath.Join(home, "rt"))
	refused := &clientcore.UnreachableError{Err: fmt.Errorf("dial: %w", syscall.ECONNREFUSED)}

	other := clientcore.Endpoint{Network: "unix", Address: "/tmp/x/other.sock"}
	msg := noServerError(other, false, false, refused).Error()
	for _, want := range []string{"/tmp/x/other.sock", filepath.Join(home, "rt"), "nemo server run --listen /tmp/x/other.sock"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	def := defaultEndpoint()
	if msg := noServerError(def, true, true, refused).Error(); !strings.Contains(msg, def.Address) || !strings.Contains(msg, "--autostart=false") {
		t.Errorf("autostart off: %q", msg)
	}
	other2 := errors.New("permission denied")
	if got := noServerError(other, false, false, other2); got != other2 {
		t.Errorf("an unrelated error was rewritten: %v", got)
	}

	// Through Main: exit 4 for a missing socket, for ls too.
	none := filepath.Join(home, "none.sock")
	for _, args := range [][]string{{"-S", none, "ls"}, {"-S", none, "kill", "x"}, {"--autostart=false", "ls"}} {
		if code := Main(args); code != exitUnreachable {
			t.Errorf("%v: exit %d, want %d", args, code, exitUnreachable)
		}
	}
}

// covers: CLI-USAGE-001, CLI-STUB-001
func TestUsageLines(t *testing.T) {
	root := newRoot(&globals{})
	for _, tc := range []struct {
		path []string
		want string
	}{
		{[]string{"session"}, "nemo session [command] [flags]"},
		{[]string{"client"}, "nemo client [command] [flags]"},
		{[]string{"do"}, "nemo do (ACTION | SCRIPT | -e CODE) [KEY=VALUE...] [flags]"},
		{[]string{"window", "new"}, "nemo window new [-s SESSION] [LABEL] [-- COMMAND...] [flags]"},
		{[]string{"block", "call"}, "nemo block call METHOD [ARGS] [flags]"},
		{[]string{"api", "call"}, "nemo api call METHOD [ARGS] [flags]"},
		{[]string{"kill"}, "nemo kill SESSION... [flags]"},
		{[]string{"session", "kill"}, "nemo session kill SESSION... [flags]"},
		{[]string{"block", "close"}, "nemo block close BLOCK... [flags]"},
		{[]string{"window", "close"}, "nemo window close WINDOW... [flags]"},
		{[]string{"block", "rename"}, "nemo block rename [BLOCK] LABEL [flags]"},
		{[]string{"session", "rename"}, "nemo session rename [SESSION] LABEL [flags]"},
		{[]string{"window", "rename"}, "nemo window rename [WINDOW] LABEL [flags]"},
	} {
		c := findCmd(t, root, tc.path...)
		c.InitDefaultHelpFlag() // as at run time
		if got := usageLine(c); got != tc.want {
			t.Errorf("%v usage %q, want %q", tc.path, got, tc.want)
		}
	}
	for _, path := range [][]string{{"list"}, {"session", "list"}, {"window", "list"}, {"block", "list"}, {"client", "list"}, {"api", "ls"}} {
		if c, _, err := root.Find(path); err != nil || c.Name() == path[0] {
			t.Errorf("alias %v not found (%v)", path, err)
		}
	}
	var help bytes.Buffer
	s := findCmd(t, root, "session")
	s.SetOut(&help)
	_ = s.Usage()
	if !strings.Contains(help.String(), "  nemo session [command] [flags]\n") {
		t.Errorf("session usage:\n%s", help.String())
	}

	clearNemoEnv(t)
	none := filepath.Join(tmpShort(t), "none.sock")
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"session", "bogus"}, exitUsage},
		{[]string{"-S", none, "block", "new"}, exitFailure},
		{[]string{"-S", none, "block", "stream", "a", "b"}, exitFailure},
		{[]string{"-S", none, "send-key", "--action", "bogus", "a"}, exitUsage},
		{[]string{"-S", none, "api", "call", "x", "[1]"}, exitUsage},
		{[]string{"-S", none, "kill"}, exitUsage},
	} {
		if code := Main(tc.args); code != tc.code {
			t.Errorf("%v: exit %d, want %d", tc.args, code, tc.code)
		}
	}
}

// covers: CLI-API-002
func TestReadArgsObject(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.json")
	if err := os.WriteFile(file, []byte(`{"n": 12345678901234567890}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(`{"from":"stdin"}`))
	if m, err := readArgsObject(cmd, "-"); err != nil || m["from"] != "stdin" {
		t.Errorf("stdin: %v, %v", m, err)
	}
	if m, err := readArgsObject(cmd, "@"+file); err != nil || fmt.Sprint(m["n"]) != "12345678901234567890" {
		t.Errorf("file: %v, %v (numbers must keep their digits)", m, err)
	}
	for _, bad := range []string{"[1]", "nope", `{"a":1} {}`, "@" + filepath.Join(dir, "missing")} {
		_, err := readArgsObject(cmd, bad)
		var ee *exitError
		if !errors.As(err, &ee) || ee.code != exitUsage {
			t.Errorf("%q: %v, want a usage error", bad, err)
		}
	}
}

// covers: CLI-WINDOW-INSPECT-001
func TestPrintWindow(t *testing.T) {
	view := []byte(`{"active_window_id":"window:b","windows":[
	 {"window_id":"window:a","label":"one","focused_block_id":"block:1","layers":[{"blocks":[{"block_id":"block:1","label":"shell","flavor":"f"}]}]},
	 {"window_id":"window:b","label":"two","focused_block_id":"block:3","zoomed_block_id":"block:3","layers":[{"blocks":[
	   {"block_id":"block:2","label":"x","flavor":"f"},{"block_id":"block:3","label":"y","flavor":"f"}]}]}]}`)
	var b bytes.Buffer
	if err := printWindow(&b, view, "session:s", "window:a", false); err != nil {
		t.Fatal(err)
	}
	want := "window: window:a\nsession: session:s\nlabel: one\nactive: false\nfocused-block: block:1\nzoomed-block: -\nblocks: 1\n\n" +
		"BLOCK    LABEL  FLAVOR  FOCUSED\nblock:1  shell  f       true\n"
	if b.String() != want {
		t.Errorf("text:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	if err := printWindow(&b, view, "session:s", "window:b", true); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "{\n  \"session_id\": \"session:s\",\n  \"window_id\": \"window:b\",") || !strings.Contains(b.String(), `"zoomed_block_id": "block:3"`) {
		t.Errorf("json:\n%s", b.String())
	}
}

// covers: CLI-CLIENT-002
func TestPrintClient(t *testing.T) {
	var cl clientEntry
	cl.ID = "client:0000-abcdef"
	cl.Info.Kind, cl.Info.Platform, cl.Info.Name, cl.Info.Version = "app", "macos", "nemo", "1.2"
	cl.Principal.Display, cl.Principal.Transport = "uid 501", "unix"
	cl.State = "connected"
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cl.ConnectedAt = now.Add(-90 * time.Second).Format(time.RFC3339Nano)
	var b bytes.Buffer
	_ = printClient(&b, cl, now)
	want := "label:      -\nclient:     nemo 1.2\nkind:       app\nplatform:   macos\nprincipal:  uid 501 over unix\n" +
		"connected:  1m ago\nstate:      connected\nsessions:   -\nid:         client:0000-abcdef\n"
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	cl.Info.Label = "studio"
	cl.SessionIDs = []string{"session:aaaa-111111", "session:bbbb-222222"}
	b.Reset()
	_ = printClient(&b, cl, now)
	if !strings.Contains(b.String(), "label:      studio\n") || !strings.Contains(b.String(), "sessions:   …111111, …222222\n") {
		t.Errorf("labelled client:\n%s", b.String())
	}
	cl.State = "lost"
	b.Reset()
	_ = printClient(&b, cl, now)
	if !strings.Contains(b.String(), "principal:  uid 501 over unix (connection lost)\n") || !strings.Contains(b.String(), "state:      lost\n") {
		t.Errorf("lost client:\n%s", b.String())
	}
}

// covers: CLI-API-001
func TestDescribeMethod(t *testing.T) {
	help := []byte(`{"methods":[{"name":"a.b","description":"Does a thing.","input_schema":{"type":"object"},
	  "request_example":"{\"x\": 1}","validation_notes":["first","second"]}],
	 "block_types":[{"creator":"c","methods":[{"name":"m","invoke":{"method":"c.m"},"output_schema":{"type":"object"}}]}]}`)
	e, err := findMethod(help, "a.b")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	_ = describeMethod(&b, e, "a.b")
	want := "Does a thing.\n\nMethod: a.b\n\nInput schema:\n{\n  \"type\": \"object\"\n}\n\nRequest example:\n{\"x\": 1}\n\nValidation notes:\n- first\n- second\n"
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	if _, err := findMethod(help, "c.m"); err != nil {
		t.Errorf("block method: %v", err)
	}
	_, err = findMethod(help, "m")
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != exitTarget {
		t.Errorf("short block method name: %v, want a not-found error (exit 3)", err)
	}
}
