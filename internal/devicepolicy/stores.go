// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package devicepolicy

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

const maxPolicyBytes = 1 << 20

func location() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/rex/device-policy.jsonc"
	case "freebsd":
		return "/usr/local/etc/rex/device-policy.jsonc"
	default:
		return "/etc/rex/device-policy.jsonc"
	}
}

func trusted(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0 && fi.Mode().Perm()&0022 == 0
}

// Use the same directory descriptor for permission checks and the open.
// A policy path is deliberately not configurable by a process or user.
func readFile(path string) source {
	s := source{store: Store{Kind: "file", Location: path}}
	absent := func(e error) source {
		if os.IsNotExist(e) {
			s.store.State = "absent"
		} else {
			s.err = e
		}
		return s
	}
	d, err := os.OpenFile(filepath.Dir(path), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return absent(err)
	}
	defer d.Close()
	fd, err := unix.Openat(int(d.Fd()), filepath.Base(path), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return absent(err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	dir, err := d.Stat()
	if err != nil || !trusted(dir) {
		s.err = fmt.Errorf("directory must be owned and writable only by root")
		return s
	}
	file, err := f.Stat()
	if err != nil || !file.Mode().IsRegular() || !trusted(file) {
		s.err = fmt.Errorf("expected a regular file owned and writable only by root")
		return s
	}
	s.data, s.err = io.ReadAll(io.LimitReader(f, maxPolicyBytes+1))
	if len(s.data) > maxPolicyBytes {
		s.err = fmt.Errorf("policy exceeds 1 MiB")
	}
	return s
}

func Read(version string) Report {
	stores := []source{readFile(location())}
	return merge(version, append(stores, profiles()...))
}
