// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package mesh manages authenticated connections from optional network
// helpers. A Gateway is an in-process listener. It never binds a TCP port.
package mesh

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/privatefile"

	"github.com/bbotella/NemoTerminal/internal/blockplugin"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type Policy struct{ Tail, Pair bool }
type Config struct {
	Dir, Version, HostID, RelayURL, ControlURL string
	Policy                                     Policy
	Command                                    func(string) []string
	Notify                                     func(string, any)
	Revoke                                     func(int)
}

type Gateway struct {
	cfg Config
	// op serializes owner-initiated changes. No state lock is held while
	// starting, waiting for or terminating a helper.
	op               sync.Mutex
	mu               sync.Mutex
	policy           Policy
	closed           bool
	incoming         chan net.Conn
	done             chan struct{}
	streams          map[*Connection]bool
	identities       map[identityKey]int
	next             int
	tail             tailState
	pair             pairState
	host             *instance
	allowHostMembers bool
	hostOwner        string
	hostTags         []string
	hostListen       []Listener
}

type Listener struct {
	Endpoint  string   `json:"endpoint"`
	Addresses []string `json:"addresses"`
	Transport string   `json:"transport"`
	Admission string   `json:"admission"`
}

func New(cfg Config) *Gateway {
	g := &Gateway{cfg: cfg, policy: cfg.Policy, incoming: make(chan net.Conn), done: make(chan struct{}), streams: map[*Connection]bool{}, identities: map[identityKey]int{}, next: -1}
	g.tail.state.State = "disabled"
	g.loadPair()
	return g
}

func (g *Gateway) Accept() (net.Conn, error) {
	select {
	case c := <-g.incoming:
		return c, nil
	case <-g.done:
		return nil, net.ErrClosed
	}
}

type address struct{}

func (address) Network() string   { return "mesh" }
func (address) String() string    { return "authenticated" }
func (g *Gateway) Addr() net.Addr { return address{} }

func (g *Gateway) activeLocked(p *instance) bool {
	if g.closed || p == nil {
		return false
	}
	switch p.name {
	case "tailscale":
		return g.policy.Tail && g.tail.node == p
	case "tailnet":
		return g.policy.Tail && g.host == p
	case "pair":
		return g.policy.Pair && g.pair.node == p
	}
	return false
}

// Each authorization lifetime gets a private negative namespace. Unix
// UIDs are nonnegative and Windows' local UID is -1. Never recycle a value
// after revocation, including if the same device is later approved again.
type identityKey struct {
	node     *instance
	id, user string
	tagged   bool
}
type Caller struct {
	NodeID     string   `json:"node_id"`
	Node       string   `json:"node"`
	UserID     string   `json:"user_id"`
	Login      string   `json:"login_name"`
	RemoteAddr string   `json:"remote_addr"`
	Tags       []string `json:"tags"`
}
type Identity struct {
	Caller
	Kind, Transport, Display string
	Namespace                int
	Guest                    *Guest
}

type Connection struct {
	net.Conn
	gateway   *Gateway
	node      *instance
	caller    Caller
	namespace int
	guest     *guestState
	close     sync.Once
}

func (c *Connection) Close() error {
	var err error
	c.close.Do(func() {
		g := c.gateway
		g.mu.Lock()
		delete(g.streams, c)
		g.closedStreamLocked(c)
		g.mu.Unlock()
		err = c.Conn.Close()
	})
	return err
}

func (g *Gateway) permittedLocked(p *instance, c Caller) bool {
	if !g.activeLocked(p) || c.NodeID == "" || len(c.NodeID) > 512 {
		return false
	}
	switch p.name {
	case "tailscale":
		return g.tail.state.State == "running" && ownerAllowed(g.tail.owner, g.tail.state.Tags, c, g.tail.state.AllowMembers)
	case "tailnet":
		return len(g.hostListen) > 0 && ownerAllowed(g.hostOwner, g.hostTags, c, g.allowHostMembers)
	case "pair":
		return g.canPairLocked(c.NodeID)
	}
	return false
}

func (g *Gateway) admit(ctx context.Context, p *instance, raw net.Conn, who Caller) {
	c := &Connection{Conn: raw, gateway: g, node: p, caller: who}
	g.mu.Lock()
	if !g.permittedLocked(p, who) || len(g.streams) >= 1024 {
		g.mu.Unlock()
		raw.Close()
		return
	}
	k := identityKey{node: p, id: who.NodeID}
	if p.name != "pair" {
		k.user = who.UserID
		k.tagged = len(who.Tags) > 0
	}
	if g.identities[k] == 0 {
		// Bound memory even if a large number of fresh devices arrive over
		// a single invitation. Unconfirmed peers do not need a durable ID.
		if len(g.identities) >= 8192 {
			g.mu.Unlock()
			raw.Close()
			return
		}
		g.next--
		g.identities[k] = g.next
	}
	c.namespace = g.identities[k]
	g.streams[c] = true
	g.mu.Unlock()
	select {
	case g.incoming <- c:
	case <-ctx.Done():
		c.Close()
	case <-g.done:
		c.Close()
	}
}

// Identity is checked at request time too. An invitation permits /pair
// only. The transport's key, never a request field, selects its grants.
func (c *Connection) Identity() (Identity, bool) {
	g := c.gateway
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.streams[c] || !g.permittedLocked(c.node, c.caller) {
		return Identity{}, false
	}
	who := c.caller
	id := Identity{Caller: who, Transport: c.node.name, Namespace: c.namespace}
	if c.node.name == "pair" {
		id.Transport = "pairing"
		if d, ok := g.pair.devices[who.NodeID]; ok {
			id.Kind, id.Display = "paired_device", d.Name
			if id.Display == "" {
				id.Display = "Paired device"
			}
		} else if guest := g.liveGuestLocked(who.NodeID); guest != nil {
			id.Guest = &guest.binding
			id.Kind, id.Display = "guest", "Guest"
		} else {
			return Identity{}, false
		}
	} else {
		id.Kind = "tailscale"
		id.Display = who.Login
		if id.Display == "" {
			id.Display = who.Node
		}
	}
	return id, true
}

// Filter is outside the HTTP mux, including redirects and help. Remote
// peers do not have access to the machine's network broker.
func (c *Connection) Filter(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/pair" && c.node.name == "pair" {
		c.gateway.pairHTTP(w, r, c.caller.NodeID)
		return false
	}
	id, ok := c.Identity()
	if !ok || r.URL.Path == proto.NetworkPath || id.Guest != nil && r.URL.Path != proto.DataPath {
		http.Error(w, "access refused", http.StatusForbidden)
		return false
	}
	return true
}

func (g *Gateway) disconnectLocked(p *instance, device string) {
	if p == nil {
		return
	}
	var conns []*Connection
	for c := range g.streams {
		if c.node == p && (device == "" || device == c.caller.NodeID) {
			delete(g.streams, c)
			conns = append(conns, c)
		}
	}
	for k, n := range g.identities {
		if k.node == p && (device == "" || k.id == device) {
			delete(g.identities, k)
			if g.cfg.Revoke != nil {
				go g.cfg.Revoke(n)
			}
		}
	}
	for _, c := range conns {
		go c.Close()
	}
}

func (g *Gateway) SetPolicy(policy Policy) {
	g.op.Lock()
	defer g.op.Unlock()
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.policy = policy
	var stop []*instance
	if !policy.Tail {
		stop = append(stop, g.disableTailLocked(""), g.host)
		g.disconnectLocked(g.host, "")
		g.host = nil
		g.hostListen = nil
	}
	if !policy.Pair {
		stop = append(stop, g.disablePairLocked()...)
	}
	g.mu.Unlock()
	closeAll(stop)
}

func (g *Gateway) Close() error {
	g.op.Lock()
	defer g.op.Unlock()
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	close(g.done)
	stop := []*instance{g.disableTailLocked(""), g.host}
	g.disconnectLocked(g.host, "")
	g.host = nil
	g.hostListen = nil
	stop = append(stop, g.disablePairLocked()...)
	g.mu.Unlock()
	closeAll(stop)
	return nil
}

func closeAll(nodes []*instance) {
	var wg sync.WaitGroup
	for _, p := range nodes {
		if p != nil && p.proc != nil {
			wg.Go(p.proc.Close)
		}
	}
	wg.Wait()
}

type instance struct {
	name    string
	proc    *blockplugin.Process
	events  chan json.RawMessage
	ready   chan struct{}
	first   sync.Once
	accepts chan struct{}
}

func (g *Gateway) start(ctx context.Context, name, dir string, settings any) (*instance, *proto.Error) {
	return g.startWith(ctx, name, name, dir, settings)
}

func (g *Gateway) startWith(ctx context.Context, name, program, dir string, settings any) (*instance, *proto.Error) {
	if g.cfg.Command == nil || g.cfg.Dir == "" {
		return nil, proto.Errorf("not_supported", "an installed networking helper and state directory are required")
	}
	command := g.cfg.Command(program)
	if len(command) == 0 {
		if program == "pair-rex" {
			return nil, proto.Errorf("not_supported", "Rex links need the separate rex-net-pair helper. Start the server with --pair-helper and its absolute path")
		}
		return nil, proto.Errorf("not_supported", "install the networking helper for %s", name)
	}
	if privatefile.Dir(g.cfg.Dir) != nil || privatefile.Dir(filepath.Join(g.cfg.Dir, dir)) != nil {
		return nil, proto.Errorf("internal", "cannot create private network directory")
	}
	p := &instance{name: name, events: make(chan json.RawMessage, 128), ready: make(chan struct{}), accepts: make(chan struct{}, 64)}
	timeout, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Do not call back into the owner before it has published this instance.
	// A bounded queue also tolerates a status immediately following welcome.
	overflow := make(chan struct{})
	var once sync.Once
	child, err := blockplugin.Start(timeout, blockplugin.Config{
		Name: name, Command: command, StateDir: filepath.Join(g.cfg.Dir, dir), HostID: g.cfg.HostID, Version: g.cfg.Version, Settings: settings,
		OnMessage: func(payload json.RawMessage) {
			select {
			case p.events <- payload:
			default:
				once.Do(func() { close(overflow) })
			}
		},
	})
	if err != nil {
		return nil, proto.Errorf("not_supported", "cannot start the %s networking helper", name)
	}
	p.proc = child
	go func() {
		select {
		case <-child.Done():
		case <-overflow:
			child.Close()
		}
	}()
	return p, nil
}

type event struct {
	Type       string              `json:"type"`
	ID         uint64              `json:"id"`
	Device     string              `json:"device_key"`
	Caller     Caller              `json:"caller"`
	Address    string              `json:"address"`
	Timeout    int                 `json:"timeout_ms"`
	State      string              `json:"state"`
	Error      string              `json:"error"`
	OwnerID    string              `json:"owner_id"`
	OwnerLogin string              `json:"owner_login"`
	Tailnet    string              `json:"tailnet_name"`
	DNS        string              `json:"dns_name"`
	Auth       string              `json:"auth_url"`
	Tags       []string            `json:"tags"`
	HTTPS      *proto.TailnetHTTPS `json:"https"`
	Listeners  []Listener          `json:"listeners"`
}

func (g *Gateway) monitor(p *instance) {
	defer p.first.Do(func() { close(p.ready) })
	for {
		select {
		case <-p.proc.Done():
			g.mu.Lock()
			if g.activeLocked(p) {
				g.disconnectLocked(p, "")
				switch p.name {
				case "pair":
					g.pair.node = nil
					g.pair.address = ""
					g.closeInviteLocked("unavailable")
					g.pair.problem = "pairing helper stopped"
				case "tailscale":
					g.disableTailLocked("Tailscale helper stopped")
				case "tailnet":
					g.host = nil
					g.hostListen = nil
				}
			}
			g.mu.Unlock()
			g.notify(p.name)
			return
		case raw := <-p.events:
			var msg event
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			if msg.Type == "net.accept" && msg.ID != 0 {
				g.accept(p, msg)
				continue
			}
			g.mu.Lock()
			if !g.activeLocked(p) {
				g.mu.Unlock()
				continue
			}
			notify := true
			switch msg.Type {
			case "pair.allow":
				allow := p.name == "pair" && g.canPairLocked(msg.Device)
				p.proc.Send(map[string]any{"type": "reply", "id": msg.ID, "result": map[string]bool{"allow": allow}})
				notify = false
			case "pair.address":
				if p.name == "pair" && validAddress(msg.Address) {
					g.pair.address = msg.Address
					p.first.Do(func() { close(p.ready) })
				}
			case "net.status":
				switch p.name {
				case "tailscale":
					g.tailEventLocked(p, msg)
				case "tailnet":
					g.hostEventLocked(p, msg)
				case "pair":
					if msg.State == "error" || msg.Error != "" {
						g.pair.problem = "pairing network unavailable"
						p.first.Do(func() { close(p.ready) })
					}
				}
			default:
				notify = false
			}
			g.mu.Unlock()
			if notify {
				g.notify(p.name)
			}
		}
	}
}

func (g *Gateway) accept(p *instance, msg event) {
	refuse := func() {
		p.proc.Send(map[string]any{"type": "reply", "id": msg.ID, "error": proto.Errorf("refused", "access refused")})
	}
	g.mu.Lock()
	allowed := g.permittedLocked(p, msg.Caller)
	g.mu.Unlock()
	if !allowed {
		refuse()
		return
	}
	select {
	case p.accepts <- struct{}{}:
	default:
		refuse()
		return
	}
	go func() {
		defer func() { <-p.accepts }()
		timeout := 10 * time.Second
		if msg.Timeout > 0 {
			timeout = min(timeout, time.Duration(msg.Timeout)*time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		c, err := p.proc.Accept(ctx, msg.ID)
		if err == nil {
			g.admit(ctx, p, c, msg.Caller)
		}
	}()
}

func (g *Gateway) notify(name string) {
	if g.cfg.Notify == nil {
		return
	}
	if name == "pair" {
		g.cfg.Notify("pairing_status_changed", proto.PairReply{Status: g.PairStatus(true)})
	} else if name == "tailscale" {
		g.cfg.Notify("tailscale_status_changed", proto.TailnetReply{Status: g.TailStatus(true)})
	}
}

func validAddress(s string) bool {
	return len(s) > 4 && len(s) <= 8192 && (strings.HasPrefix(s, "tc") || strings.HasPrefix(s, "rx")) && !strings.ContainsAny(s, "\r\n\t ")
}
