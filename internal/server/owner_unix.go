// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package server

import (
	"os"
	"syscall"
)

func ownAgentDir(_ string, fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

const executableExt = ""

func installed(path string, dir bool) bool {
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0022 != 0 || info.IsDir() != dir {
		return false
	}
	attrs, ok := info.Sys().(*syscall.Stat_t)
	if !ok || attrs.Uid != 0 && int(attrs.Uid) != os.Getuid() {
		return false
	}
	return dir || info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}
