// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package server

import (
	"os"

	"golang.org/x/sys/unix"
)

// foregroundPgrp returns the foreground process group of the PTY, or 0.
func foregroundPgrp(ptmx *os.File) int {
	if ptmx == nil {
		return 0
	}
	pg, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPGRP)
	if err != nil {
		return 0
	}
	return pg
}
