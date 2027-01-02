// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osutil"
	"golang.org/x/sys/windows"
)

// covers: WIN-PTY-001, WIN-SHELL-001
func TestWindowsConPTY(t *testing.T) {
	if os.Getenv("TEST_NEMO_CONSOLE") == "child" {
		var info windows.ConsoleScreenBufferInfo
		out := windows.Handle(os.Stdout.Fd())
		if err := windows.GetConsoleScreenBufferInfo(out, &info); err != nil {
			panic(err)
		}
		fmt.Printf("size-%dx%d\n", info.Size.X, info.Size.Y)
		var word string
		fmt.Scanln(&word)
		if err := windows.GetConsoleScreenBufferInfo(out, &info); err != nil {
			panic(err)
		}
		dir, _ := os.Getwd()
		fmt.Printf("ok-%s-%s-%s-%s-%dx%d\n", word, os.Getenv("tEsT_nEmO_SaMpLe"), os.Args[len(os.Args)-1], filepath.Base(dir), info.Size.X, info.Size.Y)
		os.Exit(7)
	}
	dir := filepath.Join(t.TempDir(), "zona 3")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsConPTY$", "--", `a "b" c\`)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TEST_NEMO_CONSOLE=child", "TEST_NEMO_SAMPLE=wrong", "test_nemo_sample=niño")
	dev, _, err := startPTY(cmd, winsize(100, 31, 8, 16))
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	ready := make(chan struct{}, 1)
	result := make(chan string, 1)
	go func() {
		buf := make([]byte, 1024)
		var out strings.Builder
		for {
			n, e := dev.Read(buf)
			out.Write(buf[:n])
			if strings.Contains(out.String(), "size-100x31") {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
			if e != nil {
				break
			}
		}
		result <- out.String()
	}()
	done := make(chan error, 1)
	go func() { err := cmd.Wait(); dev.finish(); done <- err }()
	select {
	case <-ready:
	case out := <-result:
		t.Fatalf("premature EOF: %q", out)
	case <-time.After(12 * time.Second):
		t.Fatal("no initial console output")
	}
	if err := resizePTY(dev, winsize(110, 40, 8, 16)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(dev, "hello\r"); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		if e == nil || cmd.ProcessState.ExitCode() != 7 {
			t.Fatalf("exit: %v", e)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child did not exit")
	}
	select {
	case out := <-result:
		if !strings.Contains(out, `ok-hello-niño-a "b" c\-zona 3-110x40`) {
			t.Fatalf("lost output %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("console did not close")
	}
}

// covers: WIN-PTY-001
func TestWindowsConsoleClose(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/d", "/q")
	dev, _, err := startPTY(cmd, winsize(80, 24, 8, 16))
	if err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	go func() { defer close(done); _ = cmd.Wait(); dev.finish() }()
	for range 4 {
		go dev.Close()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("close did not end the application")
	}
	if osutil.Alive(pid) {
		t.Fatal("pane child still alive")
	}
	if resizePTY(dev, winsize(90, 35, 8, 16)) == nil {
		t.Fatal("resized a stopped console")
	}
}
