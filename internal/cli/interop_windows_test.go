// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

// covers: WIN-PIPE-001, WIN-OPS-001, WIN-PTY-001, WIN-SHELL-001, CP-UP-001, CP-DOWN-001
func TestInteropWindows(t *testing.T) {
	bins := map[string]string{"nemo": os.Getenv("TEST_NEMO_EXE"), "rex": os.Getenv("TEST_REX_EXE")}
	if bins["rex"] == "" || bins["nemo"] == "" {
		t.Skip("requires two isolated packaged executables")
	}
	for _, combination := range [][2]string{{"nemo", "nemo"}, {"rex", "rex"}, {"rex", "nemo"}, {"nemo", "rex"}} {
		client, server := combination[0], combination[1]
		t.Run(client+"-to-"+server, func(t *testing.T) {
			dir := t.TempDir()
			work := filepath.Join(dir, "Mesa de pruebas café")
			if e := os.Mkdir(work, 0700); e != nil {
				t.Fatal(e)
			}
			// Do not hand either implementation the runner environment or the
			// developer's real user profile.
			env := []string{"HOME=" + dir, "USERPROFILE=" + dir, "LOCALAPPDATA=" + dir, "APPDATA=" + dir, "TEMP=" + dir, "TMP=" + dir}
			for _, k := range []string{"PATH", "SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "WINDIR", "ProgramFiles", "ProgramData", "USERDOMAIN", "USERNAME", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS"} {
				if v := os.Getenv(k); v != "" {
					env = append(env, k+"="+v)
				}
			}
			for _, prefix := range []string{"REX", "NEMO"} {
				env = append(env, prefix+"_AUTOSTART=0", prefix+"_CONFIG="+filepath.Join(dir, "init.lua"),
					prefix+"_RUNTIME_DIR="+filepath.Join(dir, "run"), prefix+"_STATE_DIR="+filepath.Join(dir, "state"))
			}
			invoke := func(ctx context.Context, tool string, args ...string) ([]byte, error) {
				ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, bins[tool], args...)
				cmd.Env, cmd.Dir, cmd.WaitDelay = env, work, 2*time.Second
				return cmd.Output()
			}
			run := func(tool string, args ...string) []byte {
				t.Helper()
				out, e := invoke(t.Context(), tool, args...)
				if e != nil {
					msg := ""
					if ee, ok := e.(*exec.ExitError); ok {
						msg = string(ee.Stderr)
					}
					t.Fatalf("%s %s: %v %.380s", tool, strings.Join(args, " "), e, msg)
				}
				return out
			}
			t.Cleanup(func() { _, _ = invoke(context.Background(), server, "server", "stop", "--discard") })
			var started struct {
				Endpoint string
				Started  bool
			}
			if e := json.Unmarshal(run(server, "server", "start", "--json", "--env", "INTEROP_VALUE=confirmed"), &started); e != nil || !started.Started || !strings.HasPrefix(started.Endpoint, localipc.Scheme) {
				t.Fatal("missing account pipe in server start", e)
			}
			cli := func(args ...string) []byte {
				t.Helper()
				return run(client, append([]string{"-S", started.Endpoint}, args...)...)
			}
			var status struct {
				Listeners []struct {
					Transport, Admission string
					Primary              bool
					Addresses            []string
				}
				Pairing, Tailscale struct{ State string }
			}
			if e := json.Unmarshal(cli("server", "status", "--json"), &status); e != nil || len(status.Listeners) == 0 {
				t.Fatal("missing server listener", e)
			}
			l := status.Listeners[0]
			t.Logf("listener transport=%q admission=%q primary=%v addresses=%d pairing=%q tailscale=%q", l.Transport, l.Admission, l.Primary, len(l.Addresses), status.Pairing.State, status.Tailscale.State)
			var who struct {
				Principal struct {
					Kind, Transport, SID string
					PID                  int
					UID, GID             *int
				}
			}
			if e := json.Unmarshal(cli("whoami", "--json"), &who); e != nil {
				t.Fatal(e)
			}
			p := who.Principal
			t.Logf("identity kind=%q transport=%q SID=%t PID=%t", p.Kind, p.Transport, p.SID != "", p.PID > 0)
			if p.Kind != "windows_peer" || p.Transport != "named_pipe" || p.SID == "" || p.PID <= 0 || p.UID != nil || p.GID != nil {
				t.Fatal("wrong Windows identity")
			}
			cli("new", "studio", "--cwd", work, "--shell=none", "--", "cmd.exe", "/d", "/q", "/v:off")
			cli("send", "-s", "studio", "--submit", "echo interop-%INTEROP_VALUE%")
			until := time.Now().Add(10 * time.Second)
			for !bytes.Contains(cli("capture", "-s", "studio", "--trim"), []byte("interop-confirmed")) {
				if time.Now().After(until) {
					t.Fatal("missing shell output")
				}
				time.Sleep(80 * time.Millisecond)
			}
			cli("block", "call", "-s", "studio", "resize", `{"columns":92,"rows":27,"cell_height_px":18,"cell_width_px":9}`)
			data := bytes.Repeat([]byte{0, 255, 1, 2, 47, 10, 255, 0}, 16409)
			src, remote, dst := filepath.Join(work, "muestra.txt"), filepath.Join(work, "en servidor.dat"), filepath.Join(work, "vuelta.dat")
			if e := os.WriteFile(src, data, 0600); e != nil {
				t.Fatal(e)
			}
			serverPath := ":/" + filepath.ToSlash(remote)
			cli("cp", "-s", "studio", src, serverPath)
			cli("cp", "-s", "studio", serverPath, dst)
			for _, name := range []string{remote, dst} {
				if b, e := os.ReadFile(name); e != nil || !bytes.Equal(b, data) {
					t.Fatal("file round trip", e)
				}
			}
			if !bytes.Contains(cli("ls", "--json"), []byte("studio")) {
				t.Fatal("session missing")
			}
			run(server, "server", "stop", "--discard")
			t.Logf("control, terminal, submit, capture, resize, %d-byte upload and download", len(data))
		})
	}
}
