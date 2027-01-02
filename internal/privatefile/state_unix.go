// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package privatefile

import (
	"os"
	"syscall"
)

func makePrivateDir(dir string) error { return os.MkdirAll(dir, 0700) }
func trusted(_ string, st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == os.Getuid() && st.Mode().Perm()&0077 == 0
}
