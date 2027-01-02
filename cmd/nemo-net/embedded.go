// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/privatefile"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
)

type embedded struct {
	certificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	h           *hub
	server      *tsnet.Server
	api         *local.Client
	nameFile    string
	op          sync.Mutex
	watcher     sync.WaitGroup
}

func (b *embedded) start(h *hub, m message) error {
	var o proto.TailscaleOptions
	if json.Unmarshal(m.Settings, &o) != nil {
		return refused
	}
	// tsnet normally falls back to ambient credentials. A personal node
	// enrolls only with the settings supplied over its private pipe.
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(strings.ToUpper(k), "TS_") {
			_ = os.Unsetenv(k)
		}
	}
	b.h = h
	b.nameFile = filepath.Join(m.Dir, "node-name.json")
	if o.Hostname == "" {
		_ = privatefile.Read(b.nameFile, &o.Hostname)
	}
	if o.Hostname == "" {
		o.Hostname = "nemo"
	}
	h.send(object{"type": "net.status", "state": "starting"})
	b.server = &tsnet.Server{Dir: m.Dir, Hostname: o.Hostname, ControlURL: o.ControlURL, AuthKey: o.AuthKey, AdvertiseTags: o.AdvertiseTags, Logf: logger.Discard, UserLogf: logger.Discard}
	api, e := b.server.LocalClient()
	if e != nil {
		return refused
	}
	b.api = api
	if b.certificate == nil {
		b.certificate = api.GetCertificate
	}
	if privatefile.Write(b.nameFile, o.Hostname) != nil {
		return refused
	}
	b.watcher.Go(b.watch)
	return nil
}

func userID(id tailcfg.UserID) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(int64(id), 10)
}
func ownStatus(s *ipnstate.Status) object {
	out := object{"type": "net.status", "state": "starting"}
	switch s.BackendState {
	case "NeedsLogin":
		out["state"] = "needs_login"
	case "NeedsMachineAuth":
		out["state"] = "needs_machine_auth"
	case "Stopped":
		out["state"] = "stopped"
	case "Running":
		out["state"] = "running"
	}
	if s.CurrentTailnet != nil {
		out["tailnet_name"] = s.CurrentTailnet.Name
	}
	if s.AuthURL != "" {
		out["auth_url"] = s.AuthURL
	}
	if n := s.Self; n != nil {
		out["dns_name"] = strings.TrimSuffix(n.DNSName, ".")
		out["owner_id"] = userID(n.UserID)
		if n.Tags != nil && n.Tags.Len() > 0 {
			out["tags"] = n.Tags.AsSlice()
		}
		if account, ok := s.User[n.UserID]; ok {
			out["owner_login"] = account.LoginName
		}
	}
	return out
}

func status(ctx context.Context, api *local.Client) (*ipnstate.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return api.StatusWithoutPeers(ctx)
}

// Report only changes. The node stays manageable when HTTPS is disabled
// on the tailnet, without opening a less restrictive fallback port.
func (b *embedded) watch() {
	var prev string
	var listener net.Listener
	var current string
	defer func() {
		if listener != nil {
			listener.Close()
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for b.h.ctx.Err() == nil {
		state, e := status(b.h.ctx, b.api)
		out := object{"type": "net.status", "state": "stopped"}
		dns := ""
		if e == nil && state != nil {
			out = ownStatus(state)
			if state.BackendState == "Running" {
				out["https"] = object{"state": "unavailable"}
				if n := state.Self; n != nil && state.CurrentTailnet != nil && state.CurrentTailnet.MagicDNSEnabled {
					candidate := strings.TrimSuffix(n.DNSName, ".")
					if candidate != "" && slices.Contains(state.CertDomains, candidate) {
						dns = candidate
					}
				}
			}
		}
		if current != dns && listener != nil {
			listener.Close()
			listener = nil
		}
		current = dns
		if dns != "" && listener == nil {
			// Listen inside the userspace network only. Check SNI before
			// asking the local node to obtain a certificate for this host.
			if ln, err := b.server.Listen("tcp", ":443"); err == nil {
				name := dns
				listener = tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
					if !strings.EqualFold(hello.ServerName, name) {
						return nil, refused
					}
					return b.certificate(hello)
				}})
				go acceptTS(b.h, listener, b.api, false)
			}
		}
		if dns != "" && listener != nil {
			out["https"] = object{"state": "available", "url": "https://" + dns}
		}
		data, _ := json.Marshal(out)
		if string(data) != prev {
			prev = string(data)
			b.h.send(out)
		}
		select {
		case <-b.h.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (b *embedded) command(ctx context.Context, m message) (net.Conn, error) {
	if m.Type == "net.dial" {
		// Resolve only actual nodes visible in the network map. An explicit
		// tailnet dial cannot become a regular Internet or LAN connection.
		st, e := b.api.Status(ctx)
		if e != nil {
			return nil, refused
		}
		address, ok := tailAddress(st, m.Address)
		if !ok {
			return nil, refused
		}
		return b.server.Dial(ctx, "tcp", address)
	}
	b.op.Lock()
	defer b.op.Unlock()
	switch m.Type {
	case "tailscale.login":
		return nil, b.api.StartLoginInteractive(ctx)
	case "tailscale.logout":
		return nil, b.api.Logout(ctx)
	case "tailscale.rename":
		if m.Hostname == "" {
			return nil, refused
		}
		_, err := b.api.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{Hostname: m.Hostname}, HostnameSet: true})
		if err == nil {
			err = privatefile.Write(b.nameFile, m.Hostname)
		}
		return nil, err
	}
	return nil, refused
}
func (b *embedded) close() {
	b.watcher.Wait()
	if b.server != nil {
		_ = b.server.Close()
	}
}

func tailAddress(st *ipnstate.Status, address string) (string, bool) {
	if st == nil || st.BackendState != "Running" {
		return "", false
	}
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return "", false
	}
	n, e := strconv.ParseUint(port, 10, 16)
	if e != nil || n == 0 {
		return "", false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return "", false
	}
	ip, _ := netip.ParseAddr(host)
	var selected netip.Addr
	for _, p := range st.Peer {
		if p == nil || len(p.TailscaleIPs) == 0 || p.Expired {
			continue
		}
		name := strings.TrimSuffix(strings.ToLower(p.DNSName), ".")
		if ip.IsValid() {
			if slices.Contains(p.TailscaleIPs, ip) {
				selected = ip
				break
			}
			continue
		}
		if name != host && (st.MagicDNSSuffix == "" || name != host+"."+strings.ToLower(st.MagicDNSSuffix)) {
			continue
		}
		if selected.IsValid() {
			return "", false
		}
		selected = p.TailscaleIPs[0]
	}
	if !selected.IsValid() {
		return "", false
	}
	return net.JoinHostPort(selected.String(), port), true
}
