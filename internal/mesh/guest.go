// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package mesh

import (
	"context"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// A guest is an authorization from a particular live control connection
// for a particular forwarded client. It cannot issue its own tickets.
type Guest struct{ Issuer, Client string }
type guestState struct {
	binding     Guest
	at, expires time.Time
	timer       *time.Timer
	active      int
}

func (g *Gateway) liveGuestLocked(id string) *guestState {
	entry := g.pair.guests[id]
	if entry != nil && (entry.active > 0 || time.Now().Before(entry.expires)) {
		return entry
	}
	return nil
}

func (g *Gateway) retireGuestLocked(id string) {
	if old := g.pair.guests[id]; old != nil {
		old.timer.Stop()
		delete(g.pair.guests, id)
		g.disconnectLocked(g.pair.node, id)
		g.endDeviceLocked(id)
	}
}

func (g *Gateway) resetGuestLocked(key string, entry *guestState) {
	if entry.timer != nil {
		entry.timer.Stop()
	}
	entry.expires = time.Now().Add(window)
	entry.timer = time.AfterFunc(window, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.pair.guests[key] == entry && entry.active == 0 && !time.Now().Before(entry.expires) {
			g.retireGuestLocked(key)
			g.stopUnusedLocked()
		}
	})
}

func (g *Gateway) AdmitGuest(ctx context.Context, key string, binding Guest) (string, *proto.Error) {
	if !validDevice(key) || binding.Issuer == "" || binding.Client == "" {
		return "", proto.Errorf("bad_request", "invalid guest request")
	}
	g.op.Lock()
	defer g.op.Unlock()
	if e := g.pairReady(ctx); e != nil {
		return "", e
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.pair.devices[key]; ok || g.pair.request != nil && g.pair.request.request.DeviceID == key {
		return "", proto.Errorf("conflict", "device already used for pairing")
	}
	if g.pair.address == "" {
		return "", proto.Errorf("conflict", "pairing unavailable")
	}
	entry := g.liveGuestLocked(key)
	if entry != nil && entry.binding != binding {
		return "", proto.Errorf("conflict", "device is already admitted for another client")
	}
	if entry == nil {
		if len(g.pair.guests) >= 1024 {
			return "", proto.Errorf("conflict", "too many guest devices")
		}
		g.retireGuestLocked(key)
		// Replacing a device for a forwarded client also ends its live streams.
		for id, other := range g.pair.guests {
			if other.binding == binding {
				g.retireGuestLocked(id)
			}
		}
		g.disconnectLocked(g.pair.node, key)
		entry = &guestState{binding: binding, at: time.Now()}
		g.pair.guests[key] = entry
	}
	g.resetGuestLocked(key, entry)
	return g.pair.address, nil
}

// GuestReference ties the ticket to one admission, even across a
// removal and readmission of the same forwarding tuple.
func (g *Gateway) GuestReference(b Guest) *Guest {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, e := range g.pair.guests {
		if e.binding == b && g.liveGuestLocked(key) == e {
			return &e.binding
		}
	}
	return nil
}

// BindGuest is called only after checking a single-use data ticket. A
// bare connection, idle HTTP request or failed authentication cannot keep
// the grant alive.
func (c *Connection) BindGuest(b *Guest) bool {
	g := c.gateway
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.streams[c] || c.node != g.pair.node || c.guest != nil {
		return false
	}
	entry := g.liveGuestLocked(c.caller.NodeID)
	if entry == nil || &entry.binding != b {
		return false
	}
	entry.timer.Stop()
	entry.active++
	c.guest = entry
	return true
}

func (g *Gateway) closedStreamLocked(c *Connection) {
	if guest := c.guest; guest != nil {
		guest.active--
		if guest.active == 0 && g.pair.guests[c.caller.NodeID] == guest {
			g.resetGuestLocked(c.caller.NodeID, guest)
		}
	}
}

func (g *Gateway) Detach(client string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, entry := range g.pair.guests {
		if entry.binding.Issuer == client {
			g.retireGuestLocked(key)
		}
	}
	g.stopUnusedLocked()
	g.abandonLocked(client)
}
