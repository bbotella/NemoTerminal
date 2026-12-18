// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestUnitText(t *testing.T) {
	flags := []string{"--log-level", "debug", `a "q" $HOME 100%`, `back\slash`}
	u := unitText("/home/a b/.local/bin/nemo", flags)
	if !strings.HasPrefix(u, unitMarker+"\n") {
		t.Fatalf("no marker:\n%s", u)
	}
	want := `ExecStart="/home/a b/.local/bin/nemo" "server" "run" "--log-level" "debug" "a \"q\" $$HOME 100%%" "back\\slash"`
	if !strings.Contains(u, want+"\n") {
		t.Errorf("unit:\n%s\nwant line %s", u, want)
	}
	if got := unitFlags(u); !reflect.DeepEqual(got, flags) {
		t.Errorf("unitFlags = %q", got)
	}
	if got := unitFlags(unitText("/x", nil)); len(got) != 0 {
		t.Errorf("no flags read back as %q", got)
	}
}

func TestSameBuild(t *testing.T) {
	a := "nemo 1.2.3\ncommit: abc\nbuilt: 2026-01-01\napi: revision 31 (supports 0 to 31)\n"
	b := "nemo 1.2.3\ncommit: abc\nbuilt: 2026-02-02\napi: revision 31 (supports 0 to 31)"
	if sameBuild(a) != sameBuild(b) {
		t.Error("build times should not matter")
	}
	if sameBuild(a) == sameBuild(strings.Replace(b, "abc", "abd", 1)) {
		t.Error("commits should matter")
	}
}

func TestGoArch(t *testing.T) {
	for in, want := range map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64", "i686": "386", "armv7l": "arm", "riscv64": "riscv64"} {
		if got := goArch(in); got != want {
			t.Errorf("goArch(%q) = %q", in, got)
		}
	}
}

func TestParseSSHTarget(t *testing.T) {
	tg, err := parseSSHTarget("ssh://alice@build.example.com:2222")
	if err != nil || tg.host != "build.example.com" || tg.display != "alice@build.example.com:2222" {
		t.Fatalf("got %+v, %v", tg, err)
	}
	for _, bad := range []string{"build", "unix:///x", "ssh://", "ssh://a:pw@h", "ssh://h/sock", "ssh://h?x=1"} {
		if _, err := parseSSHTarget(bad); err == nil {
			t.Errorf("parseSSHTarget(%q) succeeded", bad)
		}
	}
}

// Without systemd, install says what to do instead and changes nothing.
func TestInstallNeedsSystemd(t *testing.T) {
	if _, err := exec.LookPath("systemctl"); err == nil {
		t.Skip("this machine has systemctl")
	}
	err := systemdUser()
	if err == nil || !strings.Contains(err.Error(), "works only on Linux with systemd") || !strings.Contains(err.Error(), "nemo server start") {
		t.Errorf("systemdUser() = %v", err)
	}
}
