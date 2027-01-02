// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// covers: CLI-READY-001
func TestEarlyServerExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, winner := range []bool{false, true} {
		exit := make(chan error, 1)
		conn := new(clientcore.Conn)
		n := 0
		got, err := waitForServer(ctx, exit, func() (*clientcore.Conn, error) {
			n++
			if n == 1 {
				exit <- errors.New("exit status 9")
			} else if winner {
				return conn, nil
			}
			return nil, errors.New("not listening")
		})
		if n != 2 || ctx.Err() != nil {
			t.Fatalf("calls=%d context=%v", n, ctx.Err())
		}
		if winner {
			if got != conn || err != nil {
				t.Fatal(got, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "exit status 9") {
			t.Fatalf("startup error: %v", err)
		}
	}
	cancel()
	if _, err := waitForServer(ctx, make(chan error), func() (*clientcore.Conn, error) { return nil, errors.New("busy") }); err == nil {
		t.Fatal("cancelled start succeeded")
	}
}

// covers: CLI-READY-001
func TestServerLaunchEnvironment(t *testing.T) {
	for _, name := range []string{"RUNTIME_DIR", "STATE_DIR", "CONFIG"} {
		t.Setenv("REX_"+name, "/tmp/demo/"+name)
		t.Setenv("NEMO_"+name, "")
	}
	t.Setenv("REX_SERVER", "other")
	t.Setenv("NEMO_SESSION", "session:123")
	t.Setenv("REX_BLOCK", "block:123")
	t.Setenv("NEMO_CONFIG", "/tmp/demo/nemo.lua")
	env := strings.Join(serverLaunchEnv(), "\n")
	for _, s := range []string{"NEMO_RUNTIME_DIR=/tmp/demo/RUNTIME_DIR", "NEMO_STATE_DIR=/tmp/demo/STATE_DIR", "NEMO_CONFIG=/tmp/demo/nemo.lua"} {
		if !strings.Contains(env, s) {
			t.Error("absent", s)
		}
	}
	for _, s := range []string{"REX_SERVER=other", "NEMO_SESSION=session:123", "REX_BLOCK=block:123", "NEMO_CONFIG=/tmp/demo/CONFIG"} {
		if strings.Contains(env, s) {
			t.Error("unexpected", s)
		}
	}
}
