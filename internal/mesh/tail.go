// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package mesh

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type tailState struct {
	node       *instance
	state      proto.TailscaleStatus
	owner      string
	outgoing   map[*outbound]bool
	generation uint64
}

var labelRE = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var tagRE = regexp.MustCompile(`^tag:[a-zA-Z][a-zA-Z0-9-]*$`)

func controlURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

func ValidateTail(o proto.TailscaleOptions) *proto.Error {
	switch {
	case o.Hostname != "" && !labelRE.MatchString(o.Hostname):
		return proto.Errorf("bad_request", "hostname must be a DNS label")
	case o.ControlURL != "" && !controlURL(o.ControlURL):
		return proto.Errorf("bad_request", "use an HTTPS control URL or a loopback test server")
	case len(o.AuthKey) > 65536 || strings.ContainsAny(o.AuthKey, "\n\r\x00"):
		return proto.Errorf("bad_request", "invalid auth key")
	case len(o.AdvertiseTags) > 0 && !o.AllowMembers:
		return proto.Errorf("bad_request", "advertising a tag requires allow_tailnet_members")
	}
	for _, tag := range o.AdvertiseTags {
		if !tagRE.MatchString(tag) {
			return proto.Errorf("bad_request", "expected an ACL tag of the form tag:name")
		}
	}
	return nil
}

func ownerAllowed(owner string, tags []string, who Caller, allowMembers bool) bool {
	if who.NodeID == "" || who.UserID == "" && len(who.Tags) == 0 {
		return false
	}
	return allowMembers || owner != "" && who.UserID == owner && len(tags) == 0 && len(who.Tags) == 0
}

func (g *Gateway) TailStatus(local bool) proto.TailscaleStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	state := g.tail.state
	if !local {
		state.AuthURL = ""
		state.Error = ""
	}
	return state
}

func (g *Gateway) disableTailLocked(issue string) *instance {
	p := g.tail.node
	g.dropOutboundLocked()
	g.tail.node = nil
	g.tail.owner = ""
	g.tail.state = proto.TailscaleStatus{State: "disabled", Error: issue}
	g.disconnectLocked(p, "")
	return p
}

func (g *Gateway) tailEventLocked(p *instance, m event) {
	previous := g.tail.state
	s := proto.TailscaleStatus{State: m.State, ControlURL: previous.ControlURL, AllowMembers: previous.AllowMembers, Outbound: previous.Outbound}
	switch s.State {
	case "starting", "needs_login", "needs_machine_auth", "stopped", "running":
	default:
		g.disableTailLocked("Tailscale could not start the HTTPS listener")
		go p.proc.Close()
		return
	}
	if m.Auth != "" {
		u, err := url.Parse(m.Auth)
		if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
			s.AuthURL = m.Auth
		}
	}
	if m.OwnerLogin != "" {
		s.Account = &proto.TailnetAccount{LoginName: m.OwnerLogin}
	}
	s.Tailnet = m.Tailnet
	s.DNSName = strings.TrimSuffix(m.DNS, ".")
	s.Tags = slices.Clone(m.Tags)
	if s.State == "running" {
		s.HTTPS = &proto.TailnetHTTPS{State: "pending"}
		if m.HTTPS != nil {
			s.HTTPS = &proto.TailnetHTTPS{State: m.HTTPS.State}
			if m.HTTPS.State == "available" && s.DNSName != "" && m.HTTPS.URL == "https://"+s.DNSName {
				s.HTTPS.URL = m.HTTPS.URL
			}
		}
	}
	if g.tail.owner != "" && g.tail.owner != m.OwnerID || previous.State == "running" && s.State != "running" || !slices.Equal(s.Tags, previous.Tags) {
		g.disconnectLocked(p, "")
		g.dropOutboundLocked()
	}
	g.tail.owner = m.OwnerID
	g.tail.state = s
	p.first.Do(func() { close(p.ready) })
}

// A live policy change must not interrupt the owner's session. Remove each
// other identity from the admitted set before releasing the state lock.
func (g *Gateway) restrictTailLocked() {
	p := g.tail.node
	for c := range g.streams {
		if c.node == p && !g.permittedLocked(p, c.caller) {
			delete(g.streams, c)
			go c.Close()
		}
	}
	for k, n := range g.identities {
		if k.node != p {
			continue
		}
		if len(g.tail.state.Tags) > 0 || k.tagged || k.user != g.tail.owner || k.user == "" {
			delete(g.identities, k)
			if g.cfg.Revoke != nil {
				go g.cfg.Revoke(n)
			}
		}
	}
}

// Tailscale owns at most one node per personal server. A new control
// URL selects a distinct state directory. Disable retains the identity,
// logout requests explicit removal by Tailscale before stopping the node.
func (g *Gateway) Tailscale(ctx context.Context, op string, opt proto.TailscaleOptions) (proto.TailnetReply, *proto.Error) {
	g.op.Lock()
	defer g.op.Unlock()
	bad := func(code, msg string) (proto.TailnetReply, *proto.Error) {
		return proto.TailnetReply{}, proto.Errorf(code, "%s", msg)
	}
	g.mu.Lock()
	p := g.tail.node
	if g.closed {
		g.mu.Unlock()
		return bad("conflict", "server stopping")
	}
	if !g.policy.Tail && op != "disable" && op != "logout" {
		g.mu.Unlock()
		return bad("blocked_by_device_policy", "Tailscale disabled by device policy")
	}
	if op == "disable" || op == "logout" && p == nil {
		g.disableTailLocked("")
		g.mu.Unlock()
		closeAll([]*instance{p})
		g.notify("tailscale")
		return proto.TailnetReply{Status: g.TailStatus(true)}, nil
	}
	if op == "enable" && p != nil {
		g.tail.state.AllowMembers = opt.AllowMembers
		if !opt.Outbound {
			g.dropOutboundLocked()
		}
		g.tail.state.Outbound = opt.Outbound
		g.restrictTailLocked()
		g.mu.Unlock()
		g.notify("tailscale")
		return proto.TailnetReply{Status: g.TailStatus(true)}, nil
	}
	if op == "enable" {
		if opt.ControlURL == "" {
			opt.ControlURL = g.cfg.ControlURL
		}
		g.mu.Unlock()
		if e := ValidateTail(opt); e != nil {
			return proto.TailnetReply{}, e
		}
		dir := "tsnet"
		if opt.ControlURL != "" {
			id := sha256.Sum256([]byte(strings.TrimRight(opt.ControlURL, "/")))
			dir += fmt.Sprintf("-%x", id[:12])
		}
		// The helper sees enrollment settings only. All admission decisions
		// are made by this process, including after a live policy change.
		settings := map[string]any{}
		if opt.Hostname != "" {
			settings["hostname"] = opt.Hostname
		}
		if opt.ControlURL != "" {
			settings["control_url"] = opt.ControlURL
		}
		if opt.AuthKey != "" {
			settings["auth_key"] = opt.AuthKey
		}
		if len(opt.AdvertiseTags) != 0 {
			settings["advertise_tags"] = opt.AdvertiseTags
		}
		child, e := g.start(ctx, "tailscale", dir, settings)
		delete(settings, "auth_key")
		if e != nil {
			return proto.TailnetReply{}, e
		}
		status := proto.TailscaleStatus{State: "starting", ControlURL: opt.ControlURL, AllowMembers: opt.AllowMembers, Outbound: opt.Outbound}
		g.mu.Lock()
		g.tail = tailState{node: child, state: status}
		g.mu.Unlock()
		g.notify("tailscale")
		go g.monitor(child)
		return proto.TailnetReply{Status: status}, nil
	}
	g.mu.Unlock()
	if p == nil {
		return bad("conflict", "enable Tailscale before requesting this operation")
	}
	req := map[string]any{"type": "tailscale." + op, "timeout_ms": 10000}
	switch op {
	case "rename":
		if !labelRE.MatchString(opt.Hostname) {
			return bad("bad_request", "hostname must be a DNS label")
		}
		req["hostname"] = opt.Hostname
	case "login", "logout":
	default:
		return bad("bad_request", "unknown Tailscale operation")
	}
	timeout, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, e := p.proc.Call(timeout, req); e != nil {
		return bad("block_unavailable", "Tailscale did not complete the request")
	}
	if op == "logout" {
		g.mu.Lock()
		if g.tail.node == p {
			g.disableTailLocked("")
		}
		g.mu.Unlock()
		p.proc.Close()
		g.notify("tailscale")
	}
	return proto.TailnetReply{Status: g.TailStatus(true)}, nil
}

type outbound struct {
	net.Conn
	gateway *Gateway
}

func (c *outbound) Close() error {
	c.gateway.mu.Lock()
	delete(c.gateway.tail.outgoing, c)
	c.gateway.mu.Unlock()
	return c.Conn.Close()
}

func (g *Gateway) dropOutboundLocked() {
	g.tail.generation++
	for c := range g.tail.outgoing {
		go c.Conn.Close()
	}
	clear(g.tail.outgoing)
}

func (g *Gateway) DialTail(ctx context.Context, address string) (net.Conn, error) {
	g.mu.Lock()
	p := g.tail.node
	state := g.tail.state
	gen := g.tail.generation
	ok := g.activeLocked(p) && state.Outbound && state.State == "running"
	g.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("enable outbound Tailscale access on the local server")
	}
	raw, e := p.proc.Dial(ctx, address)
	if e != nil {
		return nil, e
	}
	g.mu.Lock()
	if !g.activeLocked(p) || g.tail.generation != gen || !g.tail.state.Outbound || g.tail.state.State != "running" {
		g.mu.Unlock()
		raw.Close()
		return nil, net.ErrClosed
	}
	conn := &outbound{raw, g}
	if g.tail.outgoing == nil {
		g.tail.outgoing = make(map[*outbound]bool)
	}
	g.tail.outgoing[conn] = true
	g.mu.Unlock()
	return conn, nil
}

// Host daemon listeners share the same admission gate and byte-stream
// protocol, but never start an embedded node or change host login state.
type HostOptions struct {
	Listen          []string `json:"listen"`
	Socket          string   `json:"socket,omitempty"`
	AllowIdentified bool     `json:"-"`
}

func (g *Gateway) StartHost(ctx context.Context, s HostOptions) error {
	g.op.Lock()
	defer g.op.Unlock()
	g.mu.Lock()
	if !g.policy.Tail || g.closed || g.host != nil {
		g.mu.Unlock()
		return fmt.Errorf("host Tailscale listener unavailable")
	}
	g.mu.Unlock()
	p, e := g.start(ctx, "tailnet", "tailnet", s)
	if e != nil {
		return e
	}
	g.mu.Lock()
	g.host = p
	g.allowHostMembers = s.AllowIdentified
	g.mu.Unlock()
	go g.monitor(p)
	select {
	case <-p.ready:
		g.mu.Lock()
		ok := g.host == p && len(g.hostListen) > 0
		g.mu.Unlock()
		if ok {
			return nil
		}
	case <-ctx.Done():
	case <-time.After(15 * time.Second):
	}
	p.proc.Close()
	return fmt.Errorf("host Tailscale listener did not start")
}

func (g *Gateway) hostEventLocked(p *instance, m event) {
	if m.State != "running" || g.hostOwner != "" && g.hostOwner != m.OwnerID || !slices.Equal(g.hostTags, m.Tags) {
		g.disconnectLocked(p, "")
	}
	g.hostOwner, g.hostTags = m.OwnerID, slices.Clone(m.Tags)
	g.hostListen = nil
	if m.State == "running" {
		g.hostListen = slices.Clone(m.Listeners)
	}
	if m.State != "starting" {
		p.first.Do(func() { close(p.ready) })
	}
}

func (g *Gateway) Listeners() []Listener {
	g.mu.Lock()
	defer g.mu.Unlock()
	list := slices.Clone(g.hostListen)
	for i := range list {
		list[i].Admission = "tailnet_owner"
		if g.allowHostMembers {
			list[i].Admission = "tailnet_identified"
		}
	}
	s := g.tail.state
	if s.HTTPS != nil && s.HTTPS.URL != "" {
		rule := "tailnet_owner"
		if s.AllowMembers {
			rule = "tailnet_identified"
		}
		list = append(list, Listener{Endpoint: s.HTTPS.URL, Transport: "tailscale", Addresses: []string{s.HTTPS.URL}, Admission: rule})
	}
	return list
}
