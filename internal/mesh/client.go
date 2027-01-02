// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/privatefile"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/types/key"
)

// A paired host's registry entry is safe to export. The opaque reference
// only has meaning in this user's private directory.
type credentials struct {
	Address string          `json:"address"`
	Key     key.NodePrivate `json:"key"`
}
type enrollment struct {
	owner, id, name, code string
	credential            credentials
	node                  *instance
	transport             *http.Transport
	timer                 *time.Timer
	busy                  bool
}
type clientState struct {
	pending map[string]*enrollment
	peers   map[string]*instance
}

func (s *clientState) init() {
	s.pending = make(map[string]*enrollment)
	s.peers = make(map[string]*instance)
}

func (s *clientState) removeLocked(j *enrollment) *instance {
	if j == nil || s.pending[j.owner] != j {
		return nil
	}
	delete(s.pending, j.owner)
	if j.timer != nil {
		j.timer.Stop()
	}
	if j.transport != nil {
		j.transport.CloseIdleConnections()
	}
	return j.node
}

func (s *clientState) closeLocked() []*instance {
	var nodes []*instance
	for _, j := range s.pending {
		nodes = append(nodes, s.removeLocked(j))
	}
	for _, p := range s.peers {
		nodes = append(nodes, p)
	}
	clear(s.peers)
	return nodes
}

func (g *Gateway) abandonLocked(client string) {
	s := &g.pair.clients
	if p := s.removeLocked(s.pending[client]); p != nil {
		go p.proc.Close()
	}
}

func (g *Gateway) abandon(j *enrollment) {
	g.mu.Lock()
	p := g.pair.clients.removeLocked(j)
	g.mu.Unlock()
	if p != nil {
		p.proc.Close()
	}
}

var codePattern = regexp.MustCompile(`^[0-9]{6}$`)

func invitation(link string) (address, name, token string, ok bool) {
	if len(link) > 16384 {
		return
	}
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "rex" || u.Host != "pair" || u.User != nil || u.Path != "" || u.Fragment != "" {
		return
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil || len(q["a"]) != 1 || len(q["t"]) != 1 || len(q["n"]) > 1 {
		return
	}
	address, name, token = q.Get("a"), cleanName(q.Get("n")), q.Get("t")
	raw, e := base64.RawURLEncoding.Strict().DecodeString(token)
	if name == "" {
		name = "Nemo"
	}
	ok = validAddress(address) && e == nil && len(raw) == 16 && len(token) == 22
	return
}

func (g *Gateway) openTunnel(ctx context.Context, cred credentials) (*instance, *proto.Error) {
	program := "pair-native"
	if strings.HasPrefix(cred.Address, "rx") {
		program = "pair-rex"
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	p, e := g.startWith(ctx, "pair", program, "peers", g.pairSettings("dial"))
	if e != nil {
		return nil, e
	}
	// Dial helpers never have permission to supply inbound connections.
	go func() {
		for {
			select {
			case <-p.events:
			case <-p.proc.Done():
				return
			}
		}
	}()
	_, e = p.proc.Call(ctx, map[string]any{"type": "pair.open", "address": cred.Address, "device_key": cred.Key, "tunnel": "1"})
	if e != nil {
		p.proc.Close()
		return nil, proto.Errorf("block_unavailable", "cannot contact the paired server")
	}
	return p, nil
}

type outcome struct{ State, Code string }

func (j *enrollment) exchange(ctx context.Context, body []byte) (outcome, *proto.Error) {
	var result outcome
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, "http://rex/pair", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	// RoundTrip deliberately does not follow redirects or use system proxies.
	resp, err := j.transport.RoundTrip(req)
	if err != nil {
		return result, proto.Errorf("block_unavailable", "connection lost while pairing")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if err != nil || len(b) > 8192 || json.Unmarshal(b, &result) != nil || resp.StatusCode/100 != 2 {
		return result, proto.Errorf("refused", "pairing refused or expired")
	}
	return result, nil
}

func (g *Gateway) Join(ctx context.Context, owner, link, name string) (proto.JoinReply, *proto.Error) {
	var out proto.JoinReply
	address, host, token, ok := invitation(link)
	if !ok || owner == "" {
		return out, proto.Errorf("bad_request", "invalid pairing invitation")
	}
	if label := cleanName(name); label != "" {
		host = label
	}
	j := &enrollment{owner: owner, id: proto.NewToken(), name: host, busy: true, credential: credentials{address, key.NewNode()}}
	g.mu.Lock()
	clients := &g.pair.clients
	if !g.policy.Pair || g.closed {
		g.mu.Unlock()
		return out, proto.Errorf("blocked_by_device_policy", "pairing unavailable")
	}
	if clients.pending[owner] != nil || len(clients.pending) >= 8 {
		g.mu.Unlock()
		return out, proto.Errorf("conflict", "pairing already in progress")
	}
	clients.pending[owner] = j
	j.timer = time.AfterFunc(window, func() { g.abandon(j) })
	g.mu.Unlock()
	success := false
	defer func() {
		if !success {
			g.abandon(j)
		}
	}()
	p, e := g.openTunnel(ctx, j.credential)
	if e != nil {
		return out, e
	}
	g.mu.Lock()
	if clients.pending[owner] != j {
		g.mu.Unlock()
		p.proc.Close()
		return out, proto.Errorf("conflict", "pairing closed")
	}
	j.node = p
	j.transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return p.proc.Dial(ctx, "1") }, MaxResponseHeaderBytes: 8192, MaxIdleConnsPerHost: 1, IdleConnTimeout: window}
	g.mu.Unlock()
	b, _ := json.Marshal(map[string]string{"name": machine(""), "token": token})
	result, e := j.exchange(ctx, b)
	clear(b)
	if e != nil {
		return out, e
	}
	if result.State != "waiting" || !codePattern.MatchString(result.Code) {
		return out, proto.Errorf("refused", "no verification code from server")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if clients.pending[owner] != j {
		return out, proto.Errorf("conflict", "pairing closed")
	}
	j.code = result.Code
	j.busy = false
	success = true
	return proto.JoinReply{ID: j.id, Name: j.name, State: "waiting", Code: j.code}, nil
}

func (g *Gateway) Complete(ctx context.Context, owner, id string) (proto.JoinReply, *proto.Error) {
	var out proto.JoinReply
	g.mu.Lock()
	c := &g.pair.clients
	j := c.pending[owner]
	if j == nil || j.id != id || j.busy {
		g.mu.Unlock()
		return out, proto.Errorf("not_found", "no pending enrollment")
	}
	j.busy = true
	g.mu.Unlock()
	defer g.abandon(j)
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	for {
		r, e := j.exchange(ctx, nil)
		if e != nil {
			return out, e
		}
		if r.State == "allowed" {
			break
		}
		if r.State != "waiting" || r.Code != "" && r.Code != j.code {
			return out, proto.Errorf("refused", "pairing was not approved")
		}
		select {
		case <-ctx.Done():
			return out, proto.Errorf("timeout", "pairing expired")
		case <-time.After(150 * time.Millisecond):
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if c.pending[owner] != j || g.closed || !g.policy.Pair || ctx.Err() != nil {
		return out, proto.Errorf("conflict", "pairing closed")
	}
	ref := base64.RawURLEncoding.EncodeToString(randBytes())
	if privatefile.Write(g.peerFile(ref), j.credential) != nil {
		return out, proto.Errorf("internal", "cannot store device identity")
	}
	return proto.JoinReply{Name: j.name, State: "allowed", Endpoint: "pair://" + ref}, nil
}
func randBytes() []byte { var b [24]byte; _, _ = rand.Read(b[:]); return b[:] }

func (g *Gateway) peerFile(ref string) string { return filepath.Join(g.cfg.Dir, "peers", ref+".json") }
func reference(address string) string {
	ref, ok := strings.CutPrefix(address, "pair://")
	if !ok || len(ref) != 32 {
		return ""
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(ref)
	if err != nil || len(b) != 24 {
		return ""
	}
	return ref
}

func (g *Gateway) paired(ref string) (credentials, bool) {
	var cred credentials
	ok := ref != "" && privatefile.Read(g.peerFile(ref), &cred) == nil && !cred.Key.IsZero() && validAddress(cred.Address)
	return cred, ok
}
func (g *Gateway) PairedHere(address string) bool { _, ok := g.paired(reference(address)); return ok }

func (g *Gateway) Forget(address string) error {
	ref := reference(address)
	if ref == "" {
		return errors.New("invalid pairing reference")
	}
	g.op.Lock()
	defer g.op.Unlock()
	if _, ok := g.paired(ref); ok {
		if err := os.Remove(g.peerFile(ref)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	g.mu.Lock()
	p := g.pair.clients.peers[ref]
	delete(g.pair.clients.peers, ref)
	g.mu.Unlock()
	if p != nil {
		p.proc.Close()
	}
	return nil
}

func (g *Gateway) peer(ctx context.Context, ref string) (*instance, error) {
	g.op.Lock()
	defer g.op.Unlock()
	g.mu.Lock()
	permitted := g.policy.Pair && !g.closed
	peers := g.pair.clients.peers
	p := peers[ref]
	g.mu.Unlock()
	if !permitted {
		return nil, errors.New("pairing disabled by policy")
	}
	if p != nil {
		select {
		case <-p.proc.Done():
		default:
			return p, nil
		}
	}
	cred, ok := g.paired(ref)
	if !ok {
		return nil, errors.New("this device is not paired")
	}
	if p == nil && len(peers) >= 64 {
		return nil, errors.New("too many paired connections")
	}
	node, e := g.openTunnel(ctx, cred)
	if e != nil {
		return nil, e
	}
	g.mu.Lock()
	peers[ref] = node
	g.mu.Unlock()
	return node, nil
}

func (g *Gateway) DialPair(ctx context.Context, address string) (net.Conn, error) {
	ref := reference(address)
	if ref == "" {
		return nil, fmt.Errorf("invalid paired host")
	}
	node, e := g.peer(ctx, ref)
	if e != nil {
		return nil, e
	}
	return node.proc.Dial(ctx, "1")
}
