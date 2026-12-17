// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestShortProgramOutputKept runs a program that prints and exits at once,
// reading as the server does, and checks that the output is always read
// in full before the end (startPTY).
//
// covers: TERM-EXIT-001
func TestShortProgramOutputKept(t *testing.T) {
	for i := 0; i < 200; i++ {
		cmd := exec.Command("/bin/echo", "kept-ok")
		ptmx, tty, err := startPTY(cmd, &pty.Winsize{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatal(err)
		}
		tb := &termBlock{ptmx: ptmx, tty: tty}
		got := make(chan string, 1)
		go func() {
			b, _ := io.ReadAll(ptmx)
			got <- string(b)
		}()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		tb.closeTTY()
		select {
		case out := <-got:
			if !strings.Contains(out, "kept-ok") {
				t.Fatalf("run %d: read %q, want the program's output", i, out)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("run %d: the reader never saw the end", i)
		}
		ptmx.Close()
	}
}
