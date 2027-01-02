// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
)

// An existing tailscaled installation is read only. The operator owns
// daemon login, policy and any Serve routes pointing to a private socket.
type daemon struct {
	h         *hub
	api       *local.Client
	endpoints []string
	listeners []net.Listener
	watcher   sync.WaitGroup
}

func (d *daemon) start(h *hub, m message) error {
	var opts struct {
		Listen []string `json:"listen"`
		Socket string   `json:"socket"`
	}
	if json.Unmarshal(m.Settings, &opts) != nil || len(opts.Listen) == 0 || len(opts.Listen) > 32 {
		return refused
	}
	d.h = h
	// An explicit Unix socket or named pipe never needs credentials
	// from an unrelated GUI daemon on the same host.
	d.api = &local.Client{Socket: opts.Socket, UseSocketOnly: opts.Socket != "", OmitAuth: opts.Socket != ""}
	d.endpoints = opts.Listen
	state, e := status(h.ctx, d.api)
	if e != nil || !running(state) || !d.bind(state) {
		return refused
	}
	d.report(state)
	d.watcher.Go(func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-h.ctx.Done():
				return
			case <-ticker.C:
				st, _ := status(h.ctx, d.api)
				if !running(st) {
					h.send(object{"type": "net.status", "state": "stopped"})
					d.stopListeners()
					state = nil
					continue
				}
				if state == nil || !slices.Equal(state.TailscaleIPs, st.TailscaleIPs) || state.Self.ID != st.Self.ID {
					d.stopListeners()
					h.send(object{"type": "net.status", "state": "starting"})
					if !d.bind(st) {
						state = nil
						continue
					}
				}
				if state == nil || !slices.Equal(state.TailscaleIPs, st.TailscaleIPs) || state.Self.ID != st.Self.ID || state.Self.UserID != st.Self.UserID || tags(state) != tags(st) {
					d.report(st)
				}
				state = st
			}
		}
	})
	return nil
}
func tags(st *ipnstate.Status) string {
	if st.Self.Tags == nil {
		return ""
	}
	return strings.Join(st.Self.Tags.AsSlice(), ",")
}
func running(s *ipnstate.Status) bool {
	return s != nil && s.Self != nil && s.BackendState == "Running" && len(s.TailscaleIPs) != 0
}
func (d *daemon) report(s *ipnstate.Status) {
	out := ownStatus(s)
	var listeners []object
	for _, endpoint := range d.endpoints {
		addresses, proxy, _ := hostAddresses(endpoint, s.TailscaleIPs)
		transport := "tailnet"
		if proxy {
			transport = "tailnet-serve"
		}
		listeners = append(listeners, object{"endpoint": endpoint, "addresses": addresses, "transport": transport})
	}
	out["listeners"] = listeners
	d.h.send(out)
}
func hostAddresses(endpoint string, ips []netip.Addr) ([]string, bool, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, false, refused
	}
	if u.Scheme == "tailnet-serve" && u.Host == "" && strings.HasPrefix(u.Path, "/") && len(u.Path) > 1 {
		return []string{u.Path}, true, nil
	}
	if u.Scheme != "tailnet" || u.Path != "" || u.Hostname() != "" {
		return nil, false, refused
	}
	n, e := strconv.ParseUint(u.Port(), 10, 16)
	if e != nil || n == 0 {
		return nil, false, refused
	}
	var out []string
	for _, ip := range ips {
		if !tsaddr.IsTailscaleIP(ip) || ip.Zone() != "" {
			return nil, false, refused
		}
		out = append(out, net.JoinHostPort(ip.String(), u.Port()))
	}
	if len(out) == 0 {
		return nil, false, refused
	}
	return out, false, nil
}
func (d *daemon) bind(s *ipnstate.Status) bool {
	for _, ep := range d.endpoints {
		addrs, proxy, e := hostAddresses(ep, s.TailscaleIPs)
		if e != nil {
			d.stopListeners()
			return false
		}
		for _, addr := range addrs {
			var ln net.Listener
			if proxy {
				ln, e = serveSocket(addr)
			} else {
				ln, e = net.Listen("tcp", addr)
			}
			if e != nil {
				d.stopListeners()
				return false
			}
			d.listeners = append(d.listeners, ln)
			go acceptTS(d.h, ln, d.api, proxy)
		}
	}
	return true
}

func (d *daemon) command(context.Context, message) (net.Conn, error) { return nil, refused }
func (d *daemon) stopListeners() {
	for _, ln := range d.listeners {
		_ = ln.Close()
	}
	d.listeners = nil
}
func (d *daemon) close() { d.watcher.Wait(); d.stopListeners() }

func acceptTS(h *hub, ln net.Listener, api *local.Client, proxy bool) {
	slots := make(chan struct{}, 256)
	for {
		c, e := ln.Accept()
		if e != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			defer c.Close()
			servePeer(h, c, api, proxy)
		}()
	}
}
func servePeer(h *hub, c net.Conn, api *local.Client, proxy bool) {
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	addr := c.RemoteAddr().String()
	var login string
	if proxy {
		if !trustedProxy(c) {
			return
		}
		var e error
		c, addr, login, e = proxyRequest(c)
		if e != nil {
			return
		}
	}
	id, e := api.WhoIs(ctx, addr)
	if e != nil || id == nil || id.Node == nil || id.Node.StableID == "" {
		return
	}
	node := id.Node
	if !node.KeyExpiry.IsZero() && time.Now().After(node.KeyExpiry) {
		return
	}
	name := ""
	if id.UserProfile != nil {
		name = id.UserProfile.LoginName
	}
	if proxy && (node.IsTagged() || name == "" || login != name) {
		return
	}
	who := object{"node_id": string(node.StableID), "node": strings.TrimSuffix(node.Name, "."), "login_name": name, "remote_addr": addr, "user_id": userID(node.User), "tags": node.Tags}
	cancel()
	h.accept(c, who)
}

type prefixed struct {
	net.Conn
	r io.Reader
}

func (c *prefixed) Read(b []byte) (int, error) { return c.r.Read(b) }

// A privileged Serve proxy replaces these headers. Validate the client
// against the daemon as well, then dedicate the socket to one upgrade.
// Never let two requests on a reused proxy connection share authority.
func proxyRequest(c net.Conn) (net.Conn, string, string, error) {
	_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	bounded := &io.LimitedReader{R: c, N: 65536}
	buf := bufio.NewReader(bounded)
	req, e := http.ReadRequest(buf)
	if e != nil || req.Method != http.MethodGet || req.ContentLength != 0 || len(req.TransferEncoding) > 0 || req.URL.IsAbs() {
		return nil, "", "", refused
	}
	defer req.Body.Close()
	if len(req.Header.Values("X-Forwarded-For")) != 1 || len(req.Header.Values("Tailscale-User-Login")) != 1 {
		return nil, "", "", refused
	}
	ip, e := netip.ParseAddr(req.Header.Get("X-Forwarded-For"))
	if e != nil || !tsaddr.IsTailscaleIP(ip) {
		return nil, "", "", refused
	}
	login, e := new(mime.WordDecoder).DecodeHeader(req.Header.Get("Tailscale-User-Login"))
	if e != nil || login == "" {
		return nil, "", "", refused
	}
	req.Header.Del("X-Forwarded-For")
	req.Header.Del("Tailscale-User-Login")
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		req.Close = true
	}
	var first bytes.Buffer
	if req.Write(&first) != nil {
		return nil, "", "", refused
	}
	if _, e = io.CopyN(&first, buf, int64(buf.Buffered())); e != nil {
		return nil, "", "", refused
	}
	return &prefixed{c, io.MultiReader(&first, c)}, net.JoinHostPort(ip.String(), "0"), login, nil
}
