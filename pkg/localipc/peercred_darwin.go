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
		var xu *unix.Xucred
		xu, cerr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if cerr != nil {
			return
		}
		uid = int(xu.Uid)
		if xu.Ngroups > 0 {
			gid = int(xu.Groups[0])
		}
		pid, cerr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	})
	if err == nil {
		err = cerr
	}
	return
}
