// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package localipc

import (
	"context"
	"net"
	"path/filepath"
)

const Network = "unix"
const Transport = Network

func Address(dir string) string                { return filepath.Join(dir, "server.sock") }
func Listen(path string) (net.Listener, error) { return net.Listen(Network, path) }
func Dial(ctx context.Context, path string) (net.Conn, error) {
	return new(net.Dialer).DialContext(ctx, Network, path)
}
