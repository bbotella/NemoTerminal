// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package server

import (
	"fmt"
	"net"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

func localPrincipal(c net.Conn) (Principal, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return Principal{}, fmt.Errorf("not a unix connection")
	}
	uid, gid, pid, err := localipc.PeerCred(uc)
	if err != nil {
		return Principal{}, err
	}
	p := Principal{Kind: "peer", Transport: localipc.Transport, Display: fmt.Sprintf("uid %d", uid), UID: uid, GID: gid, PID: pid}
	if addr := uc.RemoteAddr(); addr != nil {
		p.RemoteAddr = addr.String()
	}
	return p, nil
}
