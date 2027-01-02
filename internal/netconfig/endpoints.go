// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package netconfig checks user-selected endpoints before a network
// helper starts or the system saves startup settings.
package netconfig

import (
	"errors"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// Listener returns either a canonical port for the daemon's own IPs,
// or an absolute path for a Tailscale Serve Unix socket.
func Listener(endpoint string) (value string, serve bool, err error) {
	invalid := errors.New("expected tailnet://:PORT or tailnet-serve:///absolute/socket")
	u, e := url.Parse(endpoint)
	if e != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(u.Path, "\x00\r\n") {
		return "", false, invalid
	}
	if u.Scheme == "tailnet-serve" && u.Host == "" && strings.HasPrefix(u.Path, "/") && len(u.Path) > 1 && path.Clean(u.Path) == u.Path {
		return u.Path, true, nil
	}
	if u.Scheme != "tailnet" || u.Path != "" || u.Host != ":"+u.Port() {
		return "", false, invalid
	}
	n, e := strconv.ParseUint(u.Port(), 10, 16)
	if e != nil || n == 0 {
		return "", false, invalid
	}
	return strconv.FormatUint(n, 10), false, nil
}

// RelayURL checks the optional map location. An invitation cannot set it.
func RelayURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Hostname() != "" && u.User == nil && u.Scheme == "https" && u.Fragment == ""
}
