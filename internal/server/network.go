// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockplugin"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The broker only handles local outbound requests. No helper is loaded
// merely by parsing an address, listing hosts or asking for status.
type networks struct {
	mu     sync.Mutex
	active map[string]*networkHelper
}

type networkHelper struct {
	name        string
	process     *blockplugin.Process
	mu          sync.Mutex
	state, link string
	changed     chan struct{}
}

func (n *networkHelper) update(payload json.RawMessage) {
	var msg struct {
		Type  string
		State string
		Link  string `json:"auth_url"`
	}
	if json.Unmarshal(payload, &msg) != nil || msg.Type != "net.status" || msg.State == "" {
		return
	}
	if u, err := url.Parse(msg.Link); err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		msg.Link = ""
	}
	n.mu.Lock()
	n.state, n.link = msg.State, msg.Link
	close(n.changed)
	n.changed = make(chan struct{})
	n.mu.Unlock()
}

func (n *networkHelper) ready(ctx context.Context) (string, string) {
	for {
		n.mu.Lock()
		state, link, changed := n.state, n.link, n.changed
		n.mu.Unlock()
		if state != "starting" {
			return state, link
		}
		select {
		case <-changed:
		case <-n.process.Done():
			return "stopped", ""
		case <-ctx.Done():
			return state, link
		}
	}
}

func (s *Server) networkStatus() []any {
	net := &s.networks
	net.mu.Lock()
	defer net.mu.Unlock()
	var names []string
	for k := range net.active {
		names = append(names, k)
	}
	slices.Sort(names)
	var out []any
	for _, k := range names {
		h := net.active[k]
		h.mu.Lock()
		state := o("network", h.name, "addresses", []string{}, "state", h.state)
		if h.link != "" {
			state = append(state, kv{"auth_url", h.link})
		}
		h.mu.Unlock()
		out = append(out, state)
	}
	return out
}

func (s *Server) networksAllowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.stopping && s.devicePolicy.Remote.Allowed && s.devicePolicy.NetworkPlugins.Allowed
}

// Require a local executable installed for this account or by the
// machine administrator. The address supplies only its scheme, never
// an executable path or an argument.
func helperProgram(name string) string { return helperExecutable("rex-net-" + name) }
func helperExecutable(filename string) string {
	var dirs []string
	if p, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(p))
	}
	if home, err := os.UserHomeDir(); err == nil {
		base := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(base) {
			base = filepath.Join(home, ".config")
		}
		dirs = append(dirs, filepath.Join(base, "nemo", "net"), filepath.Join(base, "rex", "net"))
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, filename+executableExt)
		if installed(dir, true) && installed(candidate, false) {
			return candidate
		}
	}
	return ""
}

func (s *Server) networkFor(ctx context.Context, name string) (*networkHelper, error) {
	m := &s.networks
	m.mu.Lock()
	defer m.mu.Unlock()
	if !s.networksAllowed() {
		return nil, fmt.Errorf("network plugins are disabled")
	}
	if h := m.active[name]; h != nil {
		select {
		case <-h.process.Done():
			delete(m.active, name)
		default:
			return h, nil
		}
	}
	cmd := helperProgram(name)
	if cmd == "" {
		return nil, fmt.Errorf("%s:// needs an installed rex-net-%s helper", name, name)
	}
	if m.active == nil {
		m.active = map[string]*networkHelper{}
	}
	n := &networkHelper{name: name, state: "starting", changed: make(chan struct{})}
	var state string
	if s.cfg.StateDir != "" {
		state = filepath.Join(s.cfg.StateDir, "net", name)
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := blockplugin.Start(startup, blockplugin.Config{
		Name:      name,
		Command:   []string{cmd},
		Version:   s.cfg.Version,
		HostID:    s.hostID,
		StateDir:  state,
		Settings:  map[string]any{"listen": []string{}},
		OnMessage: n.update,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot start rex-net-%s: %w", name, err)
	}
	n.process = p
	m.active[name] = n
	return n, nil
}

func (s *Server) stopNetworks() {
	m := &s.networks
	m.mu.Lock()
	all := m.active
	m.active = nil
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, n := range all {
		wg.Go(n.process.Close)
	}
	wg.Wait()
}

func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	reject := func(status int, code, message, link string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		v := o("error", message, "code", code)
		if link != "" {
			v = append(v, kv{"auth_url", link})
		}
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), proto.BytesUpgrade) || !strings.EqualFold(r.Header.Get("Connection"), "Upgrade") {
		reject(400, "bad_request", "expected a byte stream upgrade", "")
		return
	}
	nc, ok := r.Context().Value(peerKey{}).(net.Conn)
	if !ok {
		reject(403, "refused", "requires a local connection", "")
		return
	}
	principal, err := peerPrincipal(nc)
	if err != nil || principal.Kind != "peer" || principal.UID != os.Getuid() {
		reject(403, "refused", "network plugin access denied", "")
		return
	}
	address := r.URL.Query().Get("address")
	name := clientcore.BrokerName(address)
	if name == "" || len(address) > 4096 {
		reject(400, "bad_request", "invalid network address", "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var pipe net.Conn
	custom := name != "pair" && name != "tailscale"
	switch name {
	case "pair":
		pipe, err = s.mesh.DialPair(ctx, address)
	case "tailscale":
		st := s.mesh.TailStatus(true)
		if !st.Outbound || st.State != "running" {
			reject(409, "tailscale_disabled", "Tailscale outbound is disabled", "")
			return
		}
		u, _ := clientcore.WebEndpoint(address)
		pipe, err = s.mesh.DialTail(ctx, u.Host)
	default:
		if !s.networksAllowed() {
			reject(403, "refused", "network plugin access denied", "")
			return
		}
		n, e := s.networkFor(ctx, name)
		err = e
		if err != nil {
			reject(409, "network_plugin_unavailable", err.Error(), "")
			return
		}
		state, link := n.ready(ctx)
		if state != "running" {
			code := "network_plugin_unavailable"
			if state == "needs_login" {
				code = state
			}
			reject(409, code, "rex-net-"+name+": "+state, link)
			return
		}
		pipe, err = n.process.Dial(ctx, address)
	}
	if err != nil {
		reject(502, "network_dial_failed", err.Error(), "")
		return
	}
	defer pipe.Close()
	if custom && !s.networksAllowed() {
		reject(403, "refused", "network plugin access denied", "")
		return
	}
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	const switching = "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n"
	if _, err := fmt.Fprintf(buf, switching, proto.BytesUpgrade); err != nil || buf.Flush() != nil {
		return
	}
	// Read through the buffered reader: the first WebSocket bytes may
	// already have arrived. Completion of either direction closes both.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(pipe, buf.Reader)
		_ = pipe.Close()
		_ = conn.Close()
	}()
	_, _ = io.Copy(conn, pipe)
	_ = conn.Close()
	_ = pipe.Close()
	<-done
}
