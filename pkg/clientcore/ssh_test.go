// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// covers: SSH-ADDR-001
func TestParseSSH(t *testing.T) {
	for _, c := range []struct{ in, addr, sock, str, err string }{
		{in: "ssh://host", addr: "ssh://host", str: "ssh://host"},
		{in: "ssh://alice@build.example.com", addr: "ssh://alice@build.example.com"},
		{in: "ssh://alice@host:2222", addr: "ssh://alice@host:2222"},
		{in: "ssh://alice@[::1]:2222/run/rex.sock", addr: "ssh://alice@[::1]:2222", sock: "/run/rex.sock", str: "ssh://alice@[::1]:2222/run/rex.sock"},
		{in: "ssh://host/", addr: "ssh://host"},
		{in: "ssh://", err: "no host"},
		{in: "ssh://alice:pw@host", err: "password"},
		{in: "ssh://host?x=1", err: "query"},
	} {
		ep, err := ParseEndpoint(c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err = %v, want %q", c.in, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if ep.Network != "ssh" || ep.Address != c.addr || ep.Socket != c.sock {
			t.Errorf("%s: got %+v", c.in, ep)
		}
		if c.str != "" && ep.String() != c.str {
			t.Errorf("%s: String() = %q", c.in, ep.String())
		}
	}
}

// The script that finds the far server is valid sh, survives the extra
// round of quoting the remote shell applies, and tries each program in
// turn (SSH-FIND-002).
//
// covers: SSH-FIND-001 SSH-FIND-002
func TestFindScript(t *testing.T) {
	dir := t.TempDir()
	// No program at all: 127.
	cmd := exec.Command("/bin/sh", "-c", "sh -c "+shellQuote(findScript()))
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir}
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 127 {
		t.Fatalf("no program: err=%v", err)
	}
	// A rex in ~/.local/bin is found, and told to start; with autostart
	// off, only asked for its status.
	bin := filepath.Join(dir, ".local", "bin")
	writeExe(t, filepath.Join(bin, "rex"), "#!/bin/sh\necho \"rex $*\"\n")
	for env, want := range map[string]string{"": "rex server start --json", "REX_AUTOSTART=0": "rex server status --json", "NEMO_AUTOSTART=false": "rex server status --json"} {
		cmd := exec.Command("/bin/sh", "-c", "sh -c "+shellQuote(findScript()))
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
		if env != "" {
			cmd.Env = append(cmd.Env, env)
		}
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%q: %q, %v; want %q", env, out, err, want)
		}
	}
	// nemo on PATH comes first.
	writeExe(t, filepath.Join(dir, "p", "nemo"), "#!/bin/sh\necho \"nemo $*\"\n")
	cmd = exec.Command("/bin/sh", "-c", "sh -c "+shellQuote(findScript()))
	cmd.Env = []string{"PATH=" + filepath.Join(dir, "p") + ":/usr/bin:/bin", "HOME=" + dir}
	if out, err := cmd.Output(); err != nil || strings.TrimSpace(string(out)) != "nemo server start --json" {
		t.Errorf("nemo first: %q, %v", out, err)
	}
}

// covers: SSH-FIND-003
func TestSSHCache(t *testing.T) {
	f := filepath.Join(t.TempDir(), "d", "sockets.json")
	if got := cacheGet(f, "ssh://a"); got != "" {
		t.Fatalf("empty cache gave %q", got)
	}
	cachePut(f, "ssh://a", "/run/a.sock")
	cachePut(f, "ssh://b", "/run/b.sock")
	if got := cacheGet(f, "ssh://a"); got != "/run/a.sock" {
		t.Fatalf("a = %q", got)
	}
	cachePut(f, "ssh://a", "")
	if got, b := cacheGet(f, "ssh://a"), cacheGet(f, "ssh://b"); got != "" || b != "/run/b.sock" {
		t.Fatalf("after forget: a=%q b=%q", got, b)
	}
	cachePut("", "ssh://a", "/x") // no file: nothing kept, no error
}

func writeExe(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A forward socket goes only in a directory of this user that no one else
// can enter.
//
// covers: SSH-FWD-001
func TestPrivateDir(t *testing.T) {
	base := t.TempDir()
	ok := filepath.Join(base, "new", "ssh")
	if err := privateDir(ok); err != nil {
		t.Fatalf("new dir: %v", err)
	}
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(open); err == nil {
		t.Fatal("accepted a directory others can enter")
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(ok, link); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(link); err == nil {
		t.Fatal("accepted a symlink")
	}
}
