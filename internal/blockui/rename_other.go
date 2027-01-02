// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package blockui

import "errors"

func renameExclusive(src, dst string) error {
	return errors.New("exclusive rename is unavailable on this system")
}
