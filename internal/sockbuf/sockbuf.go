// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package sockbuf sizes the kernel buffers of Unix-domain connections.
package sockbuf

import "net"

// Size is the send and receive buffer a Unix connection is given. macOS
// gives a stream socket 8 KiB each way, so a 32 KiB message crosses the
// kernel in four pieces with a context switch for each; bulk streams (cp,
// forward) then run at a third to a half of what the processes can do. On
// Linux the kernel caps this at net.core.[rw]mem_max.
const Size = 512 << 10

// Grow gives c larger kernel buffers if it is a Unix connection; other
// connections are left as they are. Errors are ignored: the defaults
// still work.
func Grow(c net.Conn) {
	if u, ok := c.(*net.UnixConn); ok {
		_ = u.SetReadBuffer(Size)
		_ = u.SetWriteBuffer(Size)
	}
}
