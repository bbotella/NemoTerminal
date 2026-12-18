// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package streamrelay carries a socket's bytes over a rex.data.bytes.v1
// stream, and listens on Unix sockets the way tunnels do (spec 020
// FWD-BLOCK-003, FWD-DATA-001). Both the server's tunnel blocks and the
// client's forwards use it.
package streamrelay

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/websocket"
)

// NotSocketError is returned for a path that holds something other than a
// socket.
type NotSocketError struct{ Path string }

func (e *NotSocketError) Error() string {
	return "the path exists and is not a socket: " + e.Path
}

// InUseError is returned for a socket something answers on.
type InUseError struct{ Path string }

func (e *InUseError) Error() string {
	return fmt.Sprintf("listen unix %s: bind: address already in use", e.Path)
}

// ListenUnix listens on a Unix socket only its owner can use, making the
// directories above it (mode 0700) and replacing a socket nothing answers
// on. The listener removes the socket when it closes.
func ListenUnix(p string) (net.Listener, error) {
	if fi, err := os.Lstat(p); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, &NotSocketError{p}
		}
		if c, err := net.DialTimeout("unix", p, time.Second); err == nil {
			c.Close()
			return nil, &InUseError{p}
		}
		_ = os.Remove(p)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

const chunk = 32 << 10

type closeWriter interface{ CloseWrite() error }

// Outcome is how a relay ended.
type Outcome int

const (
	// Done: both directions ended; close the stream with 1000.
	Done Outcome = iota
	// StreamGone: the stream broke or was closed by the other side; the
	// socket has been reset.
	StreamGone
	// SocketFailed: the socket broke; the stream should close with an
	// error.
	SocketFailed
	// Canceled: ctx ended.
	Canceled
)

// Relay copies between a data stream and a socket until both directions
// have ended. An empty message from the stream ends the socket's writing
// side; the socket's end of file is sent as an empty message. It closes
// the socket, not the stream.
func Relay(ctx context.Context, ws *websocket.Conn, nc net.Conn) Outcome {
	defer nc.Close()
	type end struct {
		inbound bool
		err     error
	}
	ends := make(chan end, 2)
	go func() { // stream -> socket
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				ends <- end{true, err}
				return
			}
			if typ != websocket.MessageBinary {
				continue
			}
			if len(b) == 0 {
				if cw, ok := nc.(closeWriter); ok {
					_ = cw.CloseWrite()
				}
				ends <- end{true, nil}
				// Go on reading, for the close handshake.
				for {
					if _, _, err := ws.Read(ctx); err != nil {
						return
					}
				}
			}
			if _, err := nc.Write(b); err != nil {
				ends <- end{true, err}
				return
			}
		}
	}()
	go func() { // socket -> stream
		buf := make([]byte, chunk)
		for {
			n, err := nc.Read(buf)
			if n > 0 {
				if werr := ws.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					ends <- end{false, werr}
					return
				}
			}
			if err == io.EOF {
				ends <- end{false, ws.Write(ctx, websocket.MessageBinary, nil)}
				return
			}
			if err != nil {
				ends <- end{false, err}
				return
			}
		}
	}()
	for done := 0; done < 2; done++ {
		select {
		case e := <-ends:
			if e.err == nil {
				continue
			}
			if ctx.Err() != nil {
				return Canceled
			}
			if e.inbound {
				// The stream went away: reset the socket rather than
				// end it.
				if tc, ok := nc.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
				return StreamGone
			}
			return SocketFailed
		case <-ctx.Done():
			return Canceled
		}
	}
	return Done
}
