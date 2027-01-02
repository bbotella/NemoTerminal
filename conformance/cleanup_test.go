// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osutil"
)

var rePID = regexp.MustCompile(`"pid":\s*(\d+)`)

// stopLeftover stops a server a scenario left listening at runtime/server.sock,
// by asking it and, if it is still there after that, by its pid. Nothing is
// done when no socket is there. env is the environment that reaches it.
func stopLeftover(bin, runtime string, env []string) {
	sock := filepath.Join(runtime, "server.sock")
	if _, err := os.Stat(sock); err != nil {
		return
	}
	pid := 0
	st := exec.Command(bin, "--timeout", "3s", "server", "status", "--json")
	st.Env = env
	if out, err := st.Output(); err == nil {
		if m := rePID.FindSubmatch(out); m != nil {
			pid, _ = strconv.Atoi(string(m[1]))
		}
	}
	stop := exec.Command(bin, "--timeout", "5s", "server", "stop")
	stop.Env = env
	_ = stop.Run()
	if pid <= 0 {
		return
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if !osutil.Alive(pid) {
			return
		}
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}
