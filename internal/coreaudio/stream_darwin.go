// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Runtime operations are confined to the installed, root-owned bundle.
package coreaudio

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type Problem struct{ Code, Text string }

func (p Problem) Error() string { return p.Text }
func problem(code string) Problem {
	switch code {
	case "driver_not_installed":
		return Problem{code, "Install Nemo Audio on the server Mac with sudo nemo microphone install."}
	case "driver_inactive":
		return Problem{code, "Core Audio has not loaded both sides of the Nemo device."}
	case "permission_required":
		return Problem{code, "Run nemo microphone access locally on the server Mac and allow audio input for Nemo Audio."}
	case "busy":
		return Problem{code, "Another stream is using this virtual device."}
	case "driver_mismatch":
		return Problem{code, "Install the Nemo Audio driver that came with this server."}
	default:
		return Problem{"sound_server_unavailable", "The Nemo Audio adapter is unavailable."}
	}
}

func installed(ctx context.Context) (string, error) {
	dir := filepath.Join(HALDir, BundleName)
	b, err := inspect(dir, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", problem("driver_not_installed")
	}
	if err != nil {
		return "", problem("driver_mismatch")
	}
	if BundleHash != "" {
		if b.digest != BundleHash {
			return "", problem("driver_mismatch")
		}
	} else if signature(ctx, dir) != nil {
		return "", problem("driver_mismatch")
	}
	return dir, nil
}

func bridge(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filepath.Join(dir, Bridge), args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir()}
	cmd.WaitDelay = time.Second
	return cmd
}

func role(mic bool) string {
	if mic {
		return "mic"
	}
	return "speaker"
}

// Access is the only call which may ask macOS for permission.
func Access(ctx context.Context) (bool, error) {
	dir, err := installed(ctx)
	if err != nil {
		return false, err
	}
	return access(bridge(ctx, dir, "access"))
}
func access(cmd *exec.Cmd) (bool, error) {
	out, err := cmd.Output()
	switch strings.TrimSpace(string(out)) {
	case "granted":
		if err == nil {
			return true, nil
		}
	case "denied":
		return false, nil
	}
	return false, problem("")
}

func Probe(mic bool) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dir, err := installed(ctx)
	if err != nil {
		return false, err
	}
	return probe(bridge(ctx, dir, "probe", role(mic)))
}
func probe(cmd *exec.Cmd) (bool, error) {
	out, err := cmd.Output()
	status := strings.TrimSpace(string(out))
	if err == nil && (status == "active" || status == "ready") {
		return status == "active", nil
	}
	return false, problem(status)
}

func Open(ctx context.Context, cancel context.CancelFunc, mic bool) (*os.File, func(), error) {
	dir, err := installed(ctx)
	if err != nil {
		return nil, nil, err
	}
	// Distinct read-only inodes permit simultaneous mic and speaker streams.
	// Advisory locks are released by the kernel on abnormal process exit.
	name := Driver
	if mic {
		name = Bridge
	}
	return stream(bridge(ctx, dir, "stream", role(mic)), filepath.Join(dir, name), cancel, mic)
}

// The helper acknowledges the actual HAL start on stderr before the data
// stream can be accepted. A failed launch never falls back to another UID.
func stream(cmd *exec.Cmd, lockName string, cancel context.CancelFunc, mic bool) (*os.File, func(), error) {
	lock, err := os.Open(lockName)
	if err != nil {
		return nil, nil, problem("driver_inactive")
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, nil, problem("busy")
		}
		return nil, nil, problem("")
	}
	read, write, err := os.Pipe()
	if err != nil {
		lock.Close()
		return nil, nil, problem("")
	}
	local, remote := read, write
	if mic {
		local, remote = write, read
		cmd.Stdin = remote
	} else {
		cmd.Stdout = remote
	}
	ready, status, err := os.Pipe()
	if err != nil {
		local.Close()
		remote.Close()
		lock.Close()
		return nil, nil, problem("")
	}
	cmd.Stderr = status
	err = cmd.Start()
	status.Close()
	remote.Close()
	if err != nil {
		ready.Close()
		local.Close()
		lock.Close()
		return nil, nil, problem("")
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
		cancel()
	}()
	cleanup := sync.OnceFunc(func() {
		local.Close()
		if !mic {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		lock.Close()
	})
	_ = ready.SetReadDeadline(time.Now().Add(4 * time.Second))
	answer, err := bufio.NewReader(io.LimitReader(ready, 128)).ReadString('\n')
	ready.Close()
	if err != nil || answer != "ready\n" {
		_ = cmd.Process.Kill()
		cleanup()
		return nil, nil, problem(strings.TrimSpace(answer))
	}
	return local, cleanup, nil
}
