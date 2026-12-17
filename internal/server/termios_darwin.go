// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "golang.org/x/sys/unix"

// termiosFlags reports the terminal's echo, canonical and signal modes
// (TERM-INPUT-001).
func termiosFlags(fd int) (echo, canonical, signals bool, err error) {
	tio, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return false, false, false, err
	}
	return tio.Lflag&unix.ECHO != 0, tio.Lflag&unix.ICANON != 0, tio.Lflag&unix.ISIG != 0, nil
}
