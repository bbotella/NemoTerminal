// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package localipc

import (
	"net"

	"golang.org/x/sys/unix"
)

// PeerCred returns the credentials supplied by the kernel for the peer.
func PeerCred(c *net.UnixConn) (uid, gid, pid int, err error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, 0, 0, err
	}
	var cerr error
	err = raw.Control(func(fd uintptr) {
		var u *unix.Ucred
		u, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if cerr == nil {
			uid, gid, pid = int(u.Uid), int(u.Gid), int(u.Pid)
		}
	})
	if err == nil {
		err = cerr
	}
	return
}
