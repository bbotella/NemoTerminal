// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import "golang.org/x/sys/unix"

func renameExclusive(src, dst string) error { return unix.RenamexNp(src, dst, unix.RENAME_EXCL) }
