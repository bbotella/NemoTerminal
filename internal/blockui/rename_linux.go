// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import "golang.org/x/sys/unix"

func renameExclusive(src, dst string) error {
	return unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
}
