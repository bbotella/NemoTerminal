// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

var networkName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// NetworkName only recognizes custom networks. Built-in and listener
// schemes must never cause a third party program to be launched.
func NetworkName(addr string) string {
	name, target, ok := strings.Cut(addr, "://")
	if !ok || target == "" || !networkName.MatchString(name) || strings.ContainsAny(target, "\x00\r\n\t ") {
		return ""
	}
	switch name {
	case "unix", "tcp", "ssh", "http", "https", "ws", "wss", "npipe", "tailnet", "tailnet-serve", "login-server", "pair", "tailscale", "file":
		return ""
	}
	if u, err := url.Parse(addr); err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	return name
}

// The local server, rather than a program on the CLI's PATH, manages
// helper startup and policy. The upgraded byte pipe carries an ordinary
// control or data WebSocket handshake.
func dialNetwork(ctx context.Context, ep Endpoint) (net.Conn, error) {
	if ep.NetworkSocket == "" || NetworkName(ep.Address) == "" {
		return nil, fmt.Errorf("custom networks require a local server")
	}
	if err := CheckSocketPath(ep.NetworkSocket); err != nil {
		return nil, err
	}
	conn, err := localipc.Dial(ctx, ep.NetworkSocket)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://rex"+proto.NetworkPath+"?address="+url.QueryEscape(ep.Address), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", proto.BytesUpgrade)
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), proto.BytesUpgrade) {
		var fail struct {
			Message string `json:"error"`
			Link    string `json:"auth_url"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&fail)
		if fail.Message == "" {
			fail.Message = "network request: " + resp.Status
		}
		if fail.Link != "" && !strings.Contains(fail.Message, fail.Link) {
			fail.Message += " " + fail.Link
		}
		return nil, fmt.Errorf("%s", strings.Map(func(r rune) rune {
			if r < ' ' || r == 127 {
				return ' '
			}
			return r
		}, fail.Message))
	}
	if !stop() {
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	success = true
	return &networkPipe{conn, reader}, nil
}

type networkPipe struct {
	net.Conn
	r *bufio.Reader
}

func (c *networkPipe) Read(p []byte) (int, error) { return c.r.Read(p) }
