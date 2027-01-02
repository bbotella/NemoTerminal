// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockplugin

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The endpoint is inside the plugin's mode-0700 scratch directory.
// The header selects a single pending stream. An incomplete header
// must not tie up the listener or another opening block.
func (p *Process) acceptLoop() {
	limit := make(chan struct{}, 32)
	for {
		conn, err := p.socket.Accept()
		if err != nil {
			return
		}
		select {
		case limit <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		p.mu.Lock()
		select {
		case <-p.done:
			p.mu.Unlock()
			_ = conn.Close()
			return
		default:
			p.active[conn] = true
		}
		p.mu.Unlock()
		go func() {
			handedOff := false
			defer func() {
				if !handedOff {
					p.mu.Lock()
					delete(p.active, conn)
					p.mu.Unlock()
				}
				<-limit
			}()
			var header [17]byte
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 1 {
				_ = conn.Close()
				return
			}
			_ = conn.SetReadDeadline(time.Time{})
			key := base64.RawURLEncoding.EncodeToString(header[1:])
			p.mu.Lock()
			ch := p.streams[key]
			if ch != nil {
				delete(p.streams, key)
				select {
				case <-p.done:
				default:
					handedOff = true
					ch <- conn
					p.mu.Unlock()
					return
				}
			}
			p.mu.Unlock()
			_ = conn.Close()
		}()
	}
}

// A terminal sends bytes to the server and receives framed input.
// A caller change and its input must always be written together.
type Terminal struct {
	p      *Process
	block  string
	stream uint64
	conn   net.Conn
	mu     sync.Mutex
	closed atomic.Bool
}

var streamIDs atomic.Uint64

func (p *Process) OpenTerminal(ctx context.Context, b string, size any, term string) (*Terminal, *proto.Error) {
	n := streamIDs.Add(1)
	req := map[string]any{
		"type":       "terminal.open",
		"timeout_ms": 5000,
		"block_id":   b,
		"stream_id":  n,
		"size":       size,
		"env":        []string{"TERM=" + term, "COLORTERM=truecolor"},
	}
	c, e := p.openStream(ctx, req)
	if e != nil {
		p.cancelStream(b, n)
		return nil, e
	}
	return &Terminal{p: p, block: b, stream: n, conn: c}, nil
}

func (p *Process) openStream(ctx context.Context, req map[string]any) (net.Conn, *proto.Error) {
	return p.stream(ctx, func(token string) *proto.Error {
		req["token"] = token
		_, err := p.Call(ctx, req)
		return err
	})
}

// Accept responds to a helper's net.accept only after reserving the
// one-use token. An early connection can therefore never miss the waiter.
func (p *Process) Accept(ctx context.Context, id uint64) (net.Conn, error) {
	c, e := p.stream(ctx, func(token string) *proto.Error {
		if !p.Send(map[string]any{"type": "reply", "id": id, "result": map[string]string{"token": token}}) {
			return proto.Errorf("block_unavailable", "network process stopped")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return &connection{Conn: c, p: p}, nil
}

func (p *Process) stream(ctx context.Context, initiate func(string) *proto.Error) (net.Conn, *proto.Error) {
	token := proto.NewToken()
	wait := make(chan net.Conn, 1)
	p.mu.Lock()
	if len(p.streams) >= 256 {
		p.mu.Unlock()
		return nil, proto.Errorf("block_unavailable", "too many pending streams")
	}
	p.streams[token] = wait
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.streams, token)
		select {
		case conn := <-wait:
			delete(p.active, conn)
			_ = conn.Close()
		default:
		}
		p.mu.Unlock()
	}()
	if err := initiate(token); err != nil {
		return nil, err
	}
	select {
	case conn := <-wait:
		return conn, nil
	case <-ctx.Done():
		return nil, proto.Errorf("block_unavailable", "plugin did not connect a stream")
	case <-p.done:
		return nil, proto.Errorf("block_unavailable", "plugin stopped")
	}
}

func (p *Process) cancelStream(block string, id uint64) {
	p.Send(map[string]any{"type": "data.cancel", "block_id": block, "stream_id": id, "cause": "other"})
}

func (t *Terminal) Close() {
	if !t.closed.CompareAndSwap(false, true) {
		return
	}
	_ = t.conn.Close()
	t.p.mu.Lock()
	delete(t.p.active, t.conn)
	t.p.mu.Unlock()
	t.p.cancelStream(t.block, t.stream)
}

func (t *Terminal) Read(data []byte) (int, error) { return t.conn.Read(data) }

func (t *Terminal) frame(typ byte, payload []byte) error {
	var header [5]byte
	header[0] = typ
	binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
	_ = t.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, e := t.conn.Write(header[:]); e != nil {
		return e
	}
	_, e := t.conn.Write(payload)
	return e
}

func (t *Terminal) Input(caller, payload []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	actor := []byte{0}
	if len(caller) > 0 {
		actor = append([]byte{1}, caller...)
	}
	if err := t.frame(4, actor); err != nil {
		return err
	}
	return t.frame(1, payload)
}

func (t *Terminal) Focus(focused bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var b byte
	if focused {
		b = 1
	}
	return t.frame(3, []byte{b})
}

func (t *Terminal) Resize(cols, rows, cw, ch int) error {
	var size [16]byte
	for i, value := range []int{cols, rows, cw, ch} {
		binary.BigEndian.PutUint32(size[4*i:], uint32(value))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.frame(2, size[:])
}

// Dial asks an installed helper to make a connection on its own network.
func (p *Process) Dial(ctx context.Context, address string) (net.Conn, error) {
	c, e := p.openStream(ctx, map[string]any{"type": "net.dial", "address": address})
	if e != nil {
		return nil, e
	}
	return &connection{Conn: c, p: p}, nil
}

type connection struct {
	net.Conn
	p *Process
}

func (c *connection) Close() error {
	c.p.mu.Lock()
	delete(c.p.active, c.Conn)
	c.p.mu.Unlock()
	return c.Conn.Close()
}
