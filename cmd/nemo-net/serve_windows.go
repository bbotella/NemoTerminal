// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "net"

// The Serve Unix socket integration requires Unix peer credentials.
// The daemon's own tailnet IP listeners are available on Windows.
func serveSocket(string) (net.Listener, error) { return nil, refused }
func trustedProxy(net.Conn) bool               { return false }
