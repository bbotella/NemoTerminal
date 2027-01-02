// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"log/slog"
	"net"

	"github.com/bbotella/NemoTerminal/internal/sockbuf"
)

type peerKey struct{}

// Principal is who is on the other end of a connection (SRV-LISTEN-003).
type Principal struct {
	Kind       string `json:"kind"`
	Transport  string `json:"transport"`
	Display    string `json:"display"`
	RemoteAddr string `json:"remote_addr,omitempty"`
	UID        int    `json:"uid"`
	GID        int    `json:"gid"`
	PID        int    `json:"pid"`
}

func peerPrincipal(c net.Conn) (Principal, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return Principal{}, fmt.Errorf("not a unix connection")
	}
	uid, gid, pid, err := peerCred(uc)
	if err != nil {
		return Principal{}, err
	}
	p := Principal{Kind: "peer", Transport: "unix", Display: fmt.Sprintf("uid %d", uid), UID: uid, GID: gid, PID: pid}
	if addr := uc.RemoteAddr(); addr != nil {
		p.RemoteAddr = addr.String()
	}
	return p, nil
}

// peerListener refuses connections from other users before any byte is read
// (SRV-LISTEN-003, personal server mode).
type peerListener struct {
	net.Listener
	uid int
	log *slog.Logger
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, err := peerPrincipal(c)
		if err != nil || p.UID != l.uid {
			l.log.Warn("refusing connection", "peer_uid", p.UID, "err", err)
			c.Close()
			continue
		}
		sockbuf.Grow(c)
		return c, nil
	}
}
