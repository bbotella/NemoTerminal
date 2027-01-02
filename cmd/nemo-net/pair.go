// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/privatefile"
	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

const pairPort = 7297

type pair struct {
	h       *hub
	server  *tailcat.Server
	relays  string
	mu      sync.Mutex
	clients map[string]*tailcat.Client
	closed  bool
}
type identity struct {
	Key    key.NodePrivate
	Secret tailcat.PresharedKey
	Region tailcfg.DERPRegionID
}

func (p *pair) start(h *hub, m message) error {
	p.h = h
	var opts struct {
		Role     string `json:"role"`
		RelayURL string `json:"relay_list_url"`
	}
	if len(m.Settings) > 0 && json.Unmarshal(m.Settings, &opts) != nil {
		return refused
	}
	if opts.RelayURL != "" {
		u, e := url.Parse(opts.RelayURL)
		if e != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" || u.Fragment != "" {
			return refused
		}
		p.relays = opts.RelayURL
	}
	h.send(object{"type": "net.status", "state": "starting"})
	if opts.Role == "dial" {
		p.clients = make(map[string]*tailcat.Client)
		h.send(object{"type": "net.status", "state": "running"})
		return nil
	}
	if opts.Role != "" {
		return refused
	}

	// Select the nearest relay once. Retaining its ID and both keys makes
	// the saved address reusable after a server restart. A short invitation
	// contains a region number, never a caller-selected relay URL.
	file := filepath.Join(m.Dir, "native.json")
	var id identity
	e := privatefile.Read(file, &id)
	fresh := errors.Is(e, os.ErrNotExist)
	if fresh {
		id = identity{Key: key.NewNode(), Secret: tailcat.NewPresharedKey(), Region: -1}
	} else if e != nil || id.Key.IsZero() || id.Secret.IsZero() || id.Region <= 0 {
		return refused
	}
	ctx, cancel := context.WithTimeout(h.ctx, 25*time.Second)
	defer cancel()
	region := tailcat.ConnInfo{RegionID: id.Region}
	args := []any{tailcat.ExpandForServer}
	if p.relays != "" {
		args = append(args, tailcat.DERPMapURL(p.relays))
	}
	if e := region.Expand(ctx, args...); e != nil || len(region.Region) == 0 || region.Region[0] == nil || region.Region[0].RegionID <= 0 {
		return refused
	}
	id.Region = region.Region[0].RegionID
	if fresh && privatefile.Write(file, id) != nil {
		return refused
	}
	s := &tailcat.Server{Key: id.Key, PresharedKey: id.Secret, Region: region.Region[0], Logf: logger.Discard}
	s.AllowClient = func(k key.NodePublic) bool {
		ctx, cancel := context.WithTimeout(h.ctx, 5*time.Second)
		defer cancel()
		msg, e := h.call(ctx, object{"type": "pair.allow", "device_key": k, "timeout_ms": 5000})
		return e == nil && msg.Result.Allow
	}
	s.OnTCP = func(port uint16) func(net.Conn) {
		if port != pairPort {
			return nil
		}
		return func(c net.Conn) {
			k, ok := s.PeerKey(c.RemoteAddr())
			if !ok {
				c.Close()
				return
			}
			h.accept(c, object{"node_id": k})
		}
	}
	if e := s.StartContext(ctx); e != nil {
		return refused
	}
	p.server = s
	info, err := tailcat.ParseAddr(s.TailcatAddr())
	if err != nil {
		return refused
	}
	info.Region = nil
	info.RegionID = id.Region
	h.send(object{"type": "pair.address", "address": info.Addr()})
	h.send(object{"type": "net.status", "state": "running", "listening": true})
	return nil
}

func (p *pair) command(ctx context.Context, m message) (net.Conn, error) {
	if p.server != nil {
		var k key.NodePublic
		if m.Type != "pair.disconnect" || k.UnmarshalText([]byte(m.Device)) != nil || k.IsZero() {
			return nil, refused
		}
		p.server.DisconnectClient(k)
		return nil, nil
	}
	if m.Type == "pair.open" {
		if m.Tunnel == "" || len(m.Tunnel) > 100 || len(m.Address) > 8192 || !strings.HasPrefix(m.Address, "tc") {
			return nil, refused
		}
		info, e := tailcat.ParseAddr(tailcat.Addr(m.Address))
		if e != nil || len(info.Region) != 0 || info.RegionID <= 0 || info.PresharedKey.IsZero() || info.ServerPublic.IsZero() {
			return nil, refused
		}
		var device key.NodePrivate
		if device.UnmarshalText([]byte(m.Device)) != nil || device.IsZero() {
			return nil, refused
		}
		tc := tailcat.NewClient(tailcat.Addr(m.Address))
		tc.Key = device
		tc.Logf = logger.Discard
		tc.DERPMapURL = p.relays
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.closed || p.clients[m.Tunnel] != nil || len(p.clients) >= 64 {
			return nil, refused
		}
		p.clients[m.Tunnel] = tc
		return nil, nil
	}
	tunnel := m.Tunnel
	if m.Type == "net.dial" {
		tunnel = m.Address
	}
	p.mu.Lock()
	client := p.clients[tunnel]
	if m.Type == "pair.close" {
		delete(p.clients, tunnel)
	}
	p.mu.Unlock()
	if client == nil {
		return nil, refused
	}
	switch m.Type {
	case "net.dial":
		return client.DialTCPPort(ctx, pairPort)
	case "pair.close":
		return nil, client.Close()
	default:
		return nil, refused
	}
}
func (p *pair) close() {
	if p.server != nil {
		_ = p.server.Close()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, c := range p.clients {
		_ = c.Close()
	}
	clear(p.clients)
}
