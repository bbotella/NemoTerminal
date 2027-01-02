// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// covers: TERM-NU-001
func TestNushellCommand(t *testing.T) {
	words := []string{
		"true", "null", "false", "$env.HOME", "--help", "*.go", "~/user", "[abc]", "'", "\"",
		"\\n", "", "a;b", "π😺", "a\r\nb", "foo\x01bar",
	}
	argv := append([]string{"/bin/sh", "-c", `printf '%s\0' "$@"`, "x"}, words...)
	line := shellLine("nu", argv)
	if !strings.HasPrefix(line, `^"/bin/sh"`) || strings.ContainsAny(line, "\r\n\x01") || !strings.Contains(line, `"null"`) {
		t.Fatalf("resume line %q", line)
	}
	path, err := exec.LookPath("nu")
	if err != nil {
		t.Skip("Nu is not available")
	}
	home := t.TempDir()
	for _, base := range []string{"Library/Application Support/nushell", ".config/nushell"} {
		dir := filepath.Join(home, base)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"env", "config", "login"} {
			if err := os.WriteFile(filepath.Join(dir, name+".nu"), []byte("$env.NEMO_NU_"+strings.ToUpper(name)+" = \"yes\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	run := func(path string, args []string, want []byte) {
		t.Helper()
		cmd := exec.Command(path, args[1:]...)
		cmd.Args[0] = args[0]
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=/bin:/usr/bin", "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "LANG=en_US.UTF-8"}
		if data, err := cmd.CombinedOutput(); err != nil || !bytes.Equal(data, want) {
			t.Fatalf("launch %q: %v, got %q want %q", args, err, data, want)
		}
	}
	want := []byte(strings.Join(words, "\x00") + "\x00")
	run(path, []string{"nu", "-n", "-c", line}, want)
	for _, login := range []bool{false, true} {
		for _, interactive := range []bool{false, true} {
			cmd := append([]string(nil), argv...)
			expected := want
			if login || interactive {
				cmd[2] = `printf '%s ' "$NEMO_NU_LOGIN$NEMO_NU_ENV$NEMO_NU_CONFIG"; ` + cmd[2]
				expected = append([]byte("yesyesyes "), want...)
			}
			exe, args, _, err := spawnArgs(TerminalOptions{Command: cmd, Shell: path, Login: &login, Interactive: interactive})
			if err != nil {
				t.Fatal(err)
			}
			run(exe, args, expected)
		}
	}
}
