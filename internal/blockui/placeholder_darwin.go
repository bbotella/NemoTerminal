// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func init() {
	dataless = func(st os.FileInfo) bool {
		info, ok := st.Sys().(*syscall.Stat_t)
		return ok && info.Flags&unix.SF_DATALESS != 0
	}
}
