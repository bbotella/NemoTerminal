// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func (a *audioBlock) loadDevice() (pipe *os.File, device string, cleanup func(), err error) {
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
	if a.mic {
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
