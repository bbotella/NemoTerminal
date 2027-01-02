// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"

	"golang.org/x/sys/unix"
)

type systemAudio struct{}

func (systemAudio) status(st proto.AudioStatus, mic, active bool, issue error) proto.AudioStatus {
	problem := func(code, text string) proto.AudioStatus {
		st.Problems = []proto.AudioProblem{{Code: code, Message: text}}
		return st
	}
	if _, err := exec.LookPath("pactl"); err != nil || os.Getenv("XDG_RUNTIME_DIR") == "" {
		return problem("sound_server_unavailable", "A running user sound server and pactl are required.")
	}
	if issue != nil {
		return problem("sound_server_unavailable", issue.Error())
	}
	if st.Device == "" {
		if _, err := pulseCommand("info"); err != nil {
			return problem("sound_server_unavailable", "The sound server did not respond.")
		}
	} else if active {
		what := "sinks"
		if mic {
			what = "sources"
		}
		out, _ := pulseCommand("list", "short", what)
		for _, line := range strings.Split(out, "\n") {
			cells := strings.Fields(line)
			if len(cells) >= 3 && cells[1] == st.Device && cells[len(cells)-1] == "RUNNING" {
				st.Listening = mic
				st.Playing = !mic
				break
			}
		}
	}
	st.Ready = true
	return st
}

func pulseCommand(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pactl", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (systemAudio) open(_ context.Context, _ context.CancelFunc, mic bool) (pipe *os.File, device string, cleanup func(), err error) {
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		return nil, "", nil, errors.New("no audio backend available")
	}
	dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "nemo-audio-")
	if err != nil {
		return nil, "", nil, err
	}
	name := filepath.Join(dir, "pcm")
	var module string
	cleanup = func() {
		if module != "" {
			_, _ = pulseCommand("unload-module", module)
		}
		if pipe != nil {
			_ = pipe.Close()
		}
		_ = os.Remove(name)
		_ = os.Remove(dir)
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if strings.ContainsAny(name, " \t\n'\"\\") {
		err = errors.New("audio runtime directory must have a simple path")
		return
	}
	kind, rate, channels := "sink", "48000", "2"
	if mic {
		kind, rate, channels = "source", "16000", "1"
	}
	device = "nemo_" + kind + "_" + strings.TrimPrefix(filepath.Base(dir), "nemo-audio-")
	args := []string{
		"load-module", "module-pipe-" + kind, kind + "_name=" + device, "file=" + name,
		"format=s16le", "rate=" + rate, "channels=" + channels,
	}
	raw, e := pulseCommand(args...)
	if e != nil {
		err = fmt.Errorf("cannot create virtual %s: %w", kind, e)
		return
	}
	if _, e = strconv.ParseUint(raw, 10, 32); e != nil {
		err = errors.New("unexpected sound server module id")
		return
	}
	module = raw
	// Open only the FIFO the module made in our private directory.
	info, e := os.Lstat(name)
	if e != nil || info.Mode()&os.ModeNamedPipe == 0 {
		err = errors.New("the virtual device has no PCM pipe")
		return
	}
	pipe, err = os.OpenFile(name, os.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	return
}
