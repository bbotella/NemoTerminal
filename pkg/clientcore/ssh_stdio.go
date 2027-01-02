// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"context"
	"errors"
	"io"
	"net"
)

// One stdio channel carries a single WebSocket. The short dial context is
// used only during the handshake. The control client owns every channel.
type stdioRoute struct {
	lifetime context.Context
	program  string
}

func (s *stdioRoute) dial(ctx context.Context, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.lifetime.Err(); err != nil {
		return nil, err
	}
	var args []string
	switch s.program {
	case "nemo", "rex":
		args = []string{s.program, "__internal", "dial-stdio"}
	case "sh":
		args = []string{"sh", "-c", shellQuote(programScript(`exec "$p" __internal dial-stdio`))}
	default:
		return nil, errors.New("unknown remote CLI")
	}
	running, stop := context.WithCancel(s.lifetime)
	cmd := sshSession(running, address, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stop()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stop()
		stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stop()
		return nil, err
	}
	local, relay := net.Pipe()
	// Closing either endpoint or losing the control session unblocks both
	// copies, including an ssh child waiting indefinitely for another call.
	context.AfterFunc(running, func() {
		relay.Close()
		stdin.Close()
		stdout.Close()
	})
	go func() {
		defer stop()
		_, _ = io.Copy(stdin, relay)
	}()
	go func() {
		_, _ = io.Copy(relay, stdout)
		stop()
		_ = cmd.Wait()
	}()
	return local, nil
}
