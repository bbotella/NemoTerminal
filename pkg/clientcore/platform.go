// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

// platform names the OS the way the hello's client.platform does.
func platform() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	default:
		return runtime.GOOS
	}
}

// ErrSocketPathTooLong is the error for a Unix socket path longer than the
// system allows (CLI-CONN-003).
var ErrSocketPathTooLong = errors.New("socket path too long")

// MaxSocketPath is the longest Unix socket path the system accepts, in
// bytes: the size of sockaddr_un's sun_path less its terminating NUL.
func MaxSocketPath() int {
	switch runtime.GOOS {
	case "darwin", "freebsd", "netbsd", "openbsd":
		return 103
	default:
		return 107
	}
}

// CheckSocketPath refuses a socket path the system cannot bind or connect
// to because it is too long, naming both lengths (CLI-CONN-003).
func CheckSocketPath(path string) error {
	if localipc.Network == "npipe" && localipc.ValidPipe(path) {
		return nil
	}
	if max := MaxSocketPath(); len(path) > max {
		return fmt.Errorf("%w: %s is %d bytes, and this system allows at most %d",
			ErrSocketPathTooLong, path, len(path), max)
	}
	return nil
}
