// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
)

func inactiveStartupKey(t *testing.T) registry.Key {
	t.Helper()
	// Use an inert test key. No real Run or service entry is changed.
	key := fmt.Sprintf(`Software\NemoTerminal-Test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	k, existing, err := registry.CreateKey(registry.CURRENT_USER, key, registry.ALL_ACCESS)
	if err != nil || existing {
		t.Fatalf("new test key: %v", err)
	}
	t.Cleanup(func() {
		k.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil {
			t.Error(err)
		}
	})
	return k
}

// covers: WIN-OPS-001
func TestWindowsRegistry(t *testing.T) {
	k := inactiveStartupKey(t)
	exe := filepath.Join(t.TempDir(), "folder A", "nemo.exe")
	flags := []string{"--state-dir", `C:\test café\state A\`, "--no-fs", "--env", "SAMPLE"}
	first, err := registerSignIn(k, exe, flags, false)
	if err != nil || first.Status != "written" {
		t.Fatalf("initial: %v", err)
	}
	second, err := registerSignIn(k, exe, nil, true)
	if err != nil || second.Status != "current" || !slices.Equal(second.Flags, flags) {
		t.Fatalf("kept: %+v %v", second, err)
	}
	for _, args := range [][]string{{"--listen", "foo"}, {"--env", "KEY=private"}, {"--exit-empty"}, {"--tailscale-auth-key-file", "-"}, {"bogus"}, {"--bogus"}, {"--config", "\n"}} {
		if _, err := registerSignIn(k, exe, args, false); err == nil {
			t.Errorf("accepted %q", args[0])
		}
	}
	third, err := registerSignIn(k, exe, nil, false)
	if err != nil || len(third.Flags) != 0 {
		t.Fatal("did not clear flags")
	}
	if err := removeSignIn(k); err != nil {
		t.Fatal(err)
	}
	if err := removeSignIn(k); err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue(runValue, `"C:\other.exe" server start`); err != nil {
		t.Fatal(err)
	}
	if err := removeSignIn(k); err == nil {
		t.Fatal("deleted an unrecognized program")
	}
	if _, err := registerSignIn(k, exe, nil, false); err == nil {
		t.Fatal("replaced an unrecognized program")
	}
}

// covers: WIN-OPS-001
func TestWindowsAccountService(t *testing.T) {
	acct, err := ownService()
	if err != nil {
		t.Fatal(err)
	}
	if acct.name == "" || acct.account == "" || acct.sid == nil {
		t.Fatal("incomplete account")
	}
	for _, invalid := range [][]string{{"--env", "VALUE"}, {"--exit-empty"}, {"--listen", "invalid"}, {"--help"}, {"--config", "\n"}} {
		if err := validateWindowsFlags(invalid, false); err == nil {
			t.Errorf("accepted %q", invalid[0])
		}
	}
	if e := validateWindowsFlags([]string{"--no-fs", "--restore=false"}, false); e != nil {
		t.Fatal(e)
	}
}

// covers: WIN-OPS-001
func TestWindowsServiceHandler(t *testing.T) {
	exe := os.Getenv("TEST_NEMO_EXE")
	if exe == "" {
		t.Skip("requires standalone server")
	}
	t.Setenv("NEMO_RUNTIME_DIR", t.TempDir())
	t.Setenv("NEMO_STATE_DIR", t.TempDir())
	t.Setenv("NEMO_CONFIG", filepath.Join(t.TempDir(), "empty.lua"))
	// Test the same handler called by SCM against a live server. No service,
	// startup entry, event source or service account is installed on the runner.
	s := personalService{exe: exe, flags: []string{"--no-fs"}}
	commands := make(chan svc.ChangeRequest, 2)
	changes := make(chan svc.Status, 5)
	done := make(chan uint32, 1)
	go func() { _, code := s.Execute(nil, commands, changes); done <- code }()
	defer close(commands)
	expect := func(want svc.State) {
		t.Helper()
		select {
		case v := <-changes:
			if v.State != want {
				t.Fatalf("status %v, want %v", v.State, want)
			}
		case code := <-done:
			t.Fatalf("service exited before state %v, code %d", want, code)
		case <-time.After(22 * time.Second):
			t.Fatalf("waiting for %v", want)
		}
	}
	expect(svc.StartPending)
	expect(svc.Running)
	commands <- svc.ChangeRequest{Cmd: svc.Interrogate}
	expect(svc.Running)
	commands <- svc.ChangeRequest{Cmd: svc.Stop}
	expect(svc.StopPending)
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("service exit %d", code)
		}
	case <-time.After(18 * time.Second):
		t.Fatal("service handler never stopped")
	}
}

// covers: WIN-OPS-001, NET-TAIL-001, NET-TAIL-003, NET-PROCESS-001
func TestWindowsStartupNetworkOptions(t *testing.T) {
	for _, signIn := range []bool{false, true} {
		// An auth file may only become available at the next boot. Never
		// read it during installation or include its value in the registry.
		args := []string{"--tailscale", "--tailscale-hostname=desk", "--tailscale-auth-key-file", filepath.Join(t.TempDir(), "future.key"), "--extra-listen", "tailnet://:7297", "--pair-helper", "native"}
		if err := validateWindowsFlags(args, signIn); err != nil {
			t.Fatal(err)
		}
		for _, bad := range [][]string{
			{"--tailscale-hostname", "studio"},
			{"--tailscale", "--tailscale-hostname", "two words"},
			{"--tailscale", "--tailscale-auth-key-file", "-"},
			{"--pair-helper", "rex-net-pair.exe"},
			{"--pair-relay-list-url", "file:///relays"},
			{"--tailscale-control-url", "https://user@controller.example"},
			{"--extra-listen", "tailnet-serve:///var/run/serve.sock"},
			{"--extra-listen", "tailnet://:7297", "--extra-listen", "tailnet://:07297"},
			{"--extra-listen", "tailnet://:0"},
		} {
			if validateWindowsFlags(bad, signIn) == nil {
				t.Errorf("accepted %v in sign-in mode %t", bad, signIn)
			}
		}
	}
}
