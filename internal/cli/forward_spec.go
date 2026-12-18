// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// fwdSpec is one -L or -R forward (spec 020 FWD-CLI-SPEC-001). The listen
// side is on this machine for -L and on the server for -R; the connect
// side the other way round.
type fwdSpec struct {
	remote bool // -R
	typed  string

	// The listening end: a TCP address, or a socket.
	bind       string // an IP address, or "" for every interface
	bindLabel  string // as the label shows it: 127.0.0.1, [::1] or *
	port       uint16
	listenPath string

	// The connecting end: host and port, or a socket.
	host        string
	hostPort    uint16
	connectPath string

	agent bool // forward ssh-agent: the server picks the listening socket
}

var errFwdShape = "want [bind_address:]port:host:hostport, [bind_address:]port:socket, socket:host:hostport or socket:socket"

// splitForward splits on colons outside brackets.
func splitForward(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		case ':':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, s[start:])
}

func isSocketPart(p string) bool { return strings.Contains(p, "/") }

// parseForward reads one -L (remote false) or -R value.
func parseForward(s string, remote bool) (*fwdSpec, error) {
	f := &fwdSpec{remote: remote, typed: s}
	bad := func(format string, a ...any) error {
		return fmt.Errorf("forward %q: %s", s, fmt.Sprintf(format, a...))
	}
	shape := func() error { return bad("%s", errFwdShape) }
	p := splitForward(s)
	var bind, port, host, hport, lsock, csock string
	switch len(p) {
	case 2:
		switch {
		case isSocketPart(p[0]) && isSocketPart(p[1]):
			lsock, csock = p[0], p[1]
		case !isSocketPart(p[0]) && isSocketPart(p[1]):
			port, csock = p[0], p[1]
		default:
			return nil, shape()
		}
	case 3:
		switch {
		case isSocketPart(p[1]):
			return nil, shape()
		case isSocketPart(p[0]) && !isSocketPart(p[2]):
			lsock, host, hport = p[0], p[1], p[2]
		case isSocketPart(p[0]):
			return nil, shape()
		case isSocketPart(p[2]):
			bind, port, csock = p[0], p[1], p[2]
		default:
			port, host, hport = p[0], p[1], p[2]
		}
	case 4:
		for _, x := range p {
			if isSocketPart(x) {
				return nil, shape()
			}
		}
		bind, port, host, hport = p[0], p[1], p[2], p[3]
	default:
		return nil, shape()
	}
	if lsock == "" {
		f.bind, f.bindLabel = "127.0.0.1", "127.0.0.1"
		if bind != "" {
			b, label, ok := parseBind(bind)
			if !ok {
				return nil, bad("bind address %q is not an IP address, localhost or *", bind)
			}
			f.bind, f.bindLabel = b, label
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, bad("listen port: %q is not a number from 0 to 65535", port)
		}
		f.port = uint16(n)
	}
	if csock == "" {
		n, err := strconv.ParseUint(hport, 10, 16)
		if err != nil || n == 0 {
			return nil, bad("host port: %q is not a number from 1 to 65535", hport)
		}
		f.host, f.hostPort = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"), uint16(n)
	}
	// One side's socket is here, the other's on the server.
	var err error
	if lsock != "" {
		if f.listenPath, err = f.sidePath(lsock, remote); err != nil {
			return nil, bad("%v", err)
		}
	}
	if csock != "" {
		if f.connectPath, err = f.sidePath(csock, !remote); err != nil {
			return nil, bad("%v", err)
		}
	}
	return f, nil
}

// sidePath checks and cleans a socket path: on the server it must be
// absolute or start with ~/, and keeps its ~; here it may be relative, and
// ~/ is this machine's home directory.
func (f *fwdSpec) sidePath(p string, onServer bool) (string, error) {
	if onServer {
		switch {
		case strings.HasPrefix(p, "~/"):
			return "~/" + strings.TrimPrefix(filepath.Clean("/"+p[2:]), "/"), nil
		case filepath.IsAbs(p):
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("the socket %q is on the server, so its path has to be absolute or begin with ~/", p)
	}
	if strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, p[2:]), nil
	}
	return filepath.Abs(p)
}

// parseBind reads a bind address: an IP address (IPv6 with or without
// brackets), localhost, or * for every interface.
func parseBind(s string) (bind, label string, ok bool) {
	switch s {
	case "*":
		return "", "*", true
	case "localhost":
		return "127.0.0.1", "127.0.0.1", true
	}
	ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if err != nil || ip.Zone() != "" {
		return "", "", false
	}
	label = ip.String()
	if ip.Is6() {
		label = "[" + label + "]"
	}
	return ip.String(), label, true
}

// listenText and connectText are the two ends as labels and logs show them.
func (f *fwdSpec) listenText() string {
	if f.agent {
		return "ssh-agent"
	}
	if f.listenPath != "" {
		return f.listenPath
	}
	return f.bindLabel + ":" + strconv.Itoa(int(f.port))
}

func (f *fwdSpec) connectText() string {
	if f.connectPath != "" {
		return f.connectPath
	}
	return net.JoinHostPort(f.host, strconv.Itoa(int(f.hostPort)))
}

func (f *fwdSpec) flagName() string {
	if f.remote {
		return "-R"
	}
	return "-L"
}

// String is the forward in its normal form, as in "-L 127.0.0.1:0:db:5432".
func (f *fwdSpec) String() string {
	return f.flagName() + " " + f.listenText() + ":" + f.connectText()
}

// label is the tunnel block's label, which a later run recognises it by
// (FWD-CLI-NEW-002).
func (f *fwdSpec) label() string { return "fwd " + f.String() }

// adoptable reports whether a block left by an earlier run may be taken
// over: not when the listening end asked for any free port.
func (f *fwdSpec) adoptable() bool { return f.listenPath != "" || f.agent || f.port != 0 }

// flavor is the tunnel block flavor the forward uses.
func (f *fwdSpec) flavor() string {
	if f.remote {
		return "com.superlogical.tunnel.listen"
	}
	return "com.superlogical.tunnel.dial"
}

// blockOptions are the tunnel block's options. here is where this machine
// listens (-L) or connects (-R), for showing.
func (f *fwdSpec) blockOptions(here string) map[string]any {
	if !f.remote {
		o := map[string]any{"client_address": here}
		if f.connectPath != "" {
			o["path"] = f.connectPath
		} else {
			o["host"], o["port"] = f.host, f.hostPort
		}
		return o
	}
	o := map[string]any{"client_target": here}
	switch {
	case f.agent:
		o["ssh_agent"] = true
	case f.listenPath != "":
		o["path"] = f.listenPath
	default:
		bind := f.bind
		if bind == "" {
			bind = "0.0.0.0"
		}
		o["address"] = bind
		if f.port != 0 {
			o["port"] = f.port
		}
	}
	return o
}
