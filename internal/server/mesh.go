// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
	"github.com/bbotella/NemoTerminal/internal/mesh"
	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func meshPolicy(p devicepolicy.Policy) mesh.Policy {
	return mesh.Policy{Pair: p.Remote.Allowed && p.Pairing.Allowed, Tail: p.Remote.Allowed && p.Tailscale.Allowed}
}

// A provider is an operator setting. A pairing link can only select
// its format. It cannot provide a program name, arguments or relay URL.
func checkPairHelper(path string) bool {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return false
	}
	if filepath.Base(path) != "rex-net-pair"+executableExt {
		return false
	}
	st, e := os.Lstat(path)
	return e == nil && st.Mode().IsRegular() && installed(filepath.Dir(path), true) && installed(path, false)
}

func networkCommand(name, provider string) []string {
	if name == "pair" || name == "pair-rex" {
		// An owner can install a compatible Rex pairing helper for its own
		// invitation format. It is never downloaded or selected from PATH.
		switch provider {
		case "":
			if cmd := helperProgram("pair"); cmd != "" {
				return []string{cmd}
			}
		case "native":
		default:
			if !checkPairHelper(provider) {
				return nil
			}
			return []string{provider}
		}
		if name == "pair-rex" {
			return nil
		}
	}
	if cmd := helperExecutable("nemo-net"); cmd != "" {
		return []string{cmd}
	}
	return nil
}

// ValidatePairHelper also runs before saving a Windows startup command.
func ValidatePairHelper(selector string) error {
	if selector != "" && selector != "native" && !checkPairHelper(selector) {
		return fmt.Errorf("--pair-helper requires native or the absolute path to an installed, trusted rex-net-pair%s", executableExt)
	}
	return nil
}

func (s *Server) initMesh() error {
	var dir string
	if s.cfg.StateDir != "" {
		abs, e := filepath.Abs(s.cfg.StateDir)
		if e != nil {
			return e
		}
		dir = filepath.Join(abs, "network")
	}
	cmd := s.cfg.NetworkCommand
	if cmd == nil {
		selector := s.cfg.PairHelper
		if err := ValidatePairHelper(selector); err != nil {
			return err
		}
		cmd = func(name string) []string { return networkCommand(name, selector) }
	}
	s.mesh = mesh.New(mesh.Config{Dir: dir, Version: s.cfg.Version, HostID: s.hostID, Policy: meshPolicy(s.devicePolicy), RelayURL: s.cfg.PairRelayURL, ControlURL: s.cfg.TailscaleControl, Command: cmd, Notify: s.networkEvent, Revoke: s.revokePeer})
	return nil
}

func (s *Server) startMesh(ctx context.Context) error {
	if opt := s.cfg.Tailscale; opt != nil {
		_, e := s.mesh.Tailscale(ctx, "enable", *opt)
		s.cfg.Tailscale = nil
		if e != nil {
			return e
		}
	}
	if len(s.cfg.Tailnet.Listen) > 0 {
		if err := s.mesh.StartHost(ctx, s.cfg.Tailnet); err != nil {
			return err
		}
	}
	return nil
}

func (p Principal) local() bool {
	// The local listener already matched the UID or SID to its account.
	return p.UID == os.Getuid() && (p.Kind == "peer" ||
		p.Kind == "windows_peer" && p.Transport == localipc.Transport && p.SID != "")
}

func localClient(c *conn) bool {
	return c == nil || c.principal.local()
}

func (s *Server) networkEvent(event string, payload any) {
	if event != "tailscale_status_changed" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return
	}
	for c := range s.conns {
		if c.watch != "" && c.revision > 31 && localClient(c) {
			c.sendEvent(o("type", event, "payload", payload))
		}
	}
}

func (s *Server) revokePeer(uid int) {
	if uid >= -1 {
		return
	}
	var clients []*conn
	s.mu.Lock()
	for c := range s.conns {
		if c.principal.UID != uid {
			continue
		}
		c.token = ""
		s.detachLocked(c)
		clients = append(clients, c)
	}
	for token, t := range s.tickets {
		if t.uid == uid {
			delete(s.tickets, token)
		}
	}
	for ref, it := range s.items {
		if it.uid == uid {
			delete(s.items, ref)
		}
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.closeNow()
	}
}

func permittedOrigin(origins devicepolicy.Origins, r *http.Request) bool {
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 {
		return false
	}
	u, e := url.Parse(values[0])
	if e != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return false
	}
	// A default unrestricted machine policy leaves the server's own
	// same-origin check in effect. An explicit list may narrow or extend it.
	if origins.Any {
		return u.Scheme == "https" && strings.EqualFold(u.Host, r.Host)
	}
	for _, pattern := range origins.Patterns {
		value := strings.ToLower(u.Host)
		if strings.Contains(pattern, "://") {
			value = u.Scheme + "://" + value
		}
		if ok, _ := path.Match(pattern, value); ok {
			return true
		}
	}
	return false
}

func (s *Server) accessGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := r.Context().Value(peerKey{}).(*mesh.Connection); ok {
			s.mu.Lock()
			policy := s.devicePolicy
			s.mu.Unlock()
			if !policy.Remote.Allowed || !permittedOrigin(policy.Origins, r) {
				http.Error(w, "access refused", http.StatusForbidden)
				return
			}
			if !c.Filter(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func registerNetworkMethods() {
	for _, action := range []string{"enable", "disable", "login", "logout", "rename"} {
		methods["server.tailscale."+action] = networkAction("tailscale", action)
	}
	for _, action := range []string{"open", "close", "confirm", "reject", "remove"} {
		methods["server.pairing."+action] = networkAction("pairing", action)
	}
	for _, action := range []string{"join", "complete", "here"} {
		nemoMethods["nemo.pair."+action] = networkAction("pairing", action)
	}
}

func networkAction(kind, action string) handler {
	return func(s *Server, c *conn, payload json.RawMessage) (any, *proto.Error) {
		if s.mesh == nil || c == nil || !localClient(c) {
			return nil, proto.Errorf("refused", "a local owner connection is required")
		}
		if kind == "tailscale" {
			var opt proto.TailscaleOptions
			if len(payload) > 0 && json.Unmarshal(payload, &opt) != nil {
				return nil, proto.Errorf("bad_request", "invalid Tailscale options")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			return s.mesh.Tailscale(ctx, action, opt)
		}
		var q struct {
			Endpoint string `json:"endpoint"`
			Name     string `json:"name"`
			Device   string `json:"device_id"`
			Link     string `json:"link"`
			ID       string `json:"id"`
		}
		if len(payload) > 0 && json.Unmarshal(payload, &q) != nil {
			return nil, proto.Errorf("bad_request", "invalid pairing options")
		}
		switch action {
		case "here":
			return o("here", s.mesh.PairedHere(q.Endpoint)), nil
		case "open":
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			return s.mesh.Open(ctx, q.Name)
		case "join":
			return deferred(func() (any, *proto.Error) {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				res, err := s.mesh.Join(ctx, c.id, q.Link, q.Name)
				if err == nil && !s.activeOwner(c) {
					s.mesh.Detach(c.id)
					return nil, guestGone()
				}
				return res, err
			}), nil
		case "complete":
			return deferred(func() (any, *proto.Error) {
				out, e := s.mesh.Complete(context.Background(), c.id, q.ID)
				if e != nil {
					return nil, e
				}
				if !s.activeOwner(c) {
					_ = s.mesh.Forget(out.Endpoint)
					return nil, guestGone()
				}
				base := peerLabel(out.Name)
				for i := 1; i <= 128; i++ {
					label := base
					if i > 1 {
						label = fmt.Sprintf("%.59s %d", base, i)
					}
					host := o("label", label, "endpoints", []string{out.Endpoint}, "added_from", "pair")
					_, e = s.mHostsPut(c, rawJSON(o("host", host)))
					if e == nil {
						out.Name = label
						return out, nil
					}
					if e.Code != "conflict" {
						break
					}
				}
				_ = s.mesh.Forget(out.Endpoint)
				return nil, e
			}), nil
		}
		return s.mesh.Decide(action, q.Device)
	}
}

func (s *Server) activeOwner(c *conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.stopping && s.conns[c] && c.lostAt.IsZero() && s.guestPolicy() == nil
}

func peerLabel(name string) string {
	name = strings.TrimSpace(strings.NewReplacer(":", "-", "/", "-", "\\", "-").Replace(name))
	if name == "" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") {
		return "Nemo"
	}
	return name
}
