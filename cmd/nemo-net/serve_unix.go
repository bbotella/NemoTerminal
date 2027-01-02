// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import (
	"net"
	"os"
	"path/filepath"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

func serveSocket(name string) (net.Listener, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return nil, refused
	}
	// Listen fails if the name is already in use. Never unlink a path
	// supplied by the operator to recover from an earlier failure.
	ln, e := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if e != nil {
		return nil, e
	}
	if e = os.Chmod(name, 0600); e != nil {
		ln.Close()
		return nil, e
	}
	return ln, nil
}
func trustedProxy(c net.Conn) bool {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	uid, _, _, e := localipc.PeerCred(u)
	return e == nil && uid == 0
}
