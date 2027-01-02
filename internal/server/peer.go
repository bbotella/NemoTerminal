// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"

	"github.com/bbotella/NemoTerminal/internal/mesh"

	"github.com/bbotella/NemoTerminal/internal/sockbuf"
)

type peerKey struct{}

func peerPrincipal(c net.Conn) (Principal, error) {
	if r, ok := c.(*mesh.Connection); ok {
		id, ok := r.Identity()
		if !ok {
			return Principal{}, errors.New("admission withdrawn")
		}
		p := Principal{Kind: id.Kind, Display: id.Display, Transport: id.Transport, UID: id.Namespace, GID: -1}
		if id.Kind == "tailscale" {
			p.Node = id.Node
			p.UserID = id.UserID
			p.Login = id.Login
			p.Tags = id.Tags
			p.RemoteAddr = id.RemoteAddr
		}
		return p, nil
	}
	return localPrincipal(c)
}

// Principal is who is on the other end of a connection (SRV-LISTEN-003).
type Principal struct {
	Kind       string   `json:"kind"`
	Transport  string   `json:"transport"`
	Display    string   `json:"display"`
	RemoteAddr string   `json:"remote_addr,omitempty"`
	UID        int      `json:"uid"`
	GID        int      `json:"gid"`
	PID        int      `json:"pid"`
	SID        string   `json:"sid,omitempty"`
	Node       string   `json:"node,omitempty"`
	Login      string   `json:"login_name,omitempty"`
	UserID     string   `json:"user_id,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// Negative IDs are private server namespaces. A remote peer must not
// appear to hold the credentials of a local account.
func (p Principal) MarshalJSON() ([]byte, error) {
	type public Principal
	if p.UID >= 0 {
		return json.Marshal(public(p))
	}
	return json.Marshal(struct {
		public
		UID *int `json:"uid,omitempty"`
		GID *int `json:"gid,omitempty"`
		PID *int `json:"pid,omitempty"`
	}{public: public(p), PID: func() *int {
		if p.PID > 0 {
			return &p.PID
		}
		return nil
	}()})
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
