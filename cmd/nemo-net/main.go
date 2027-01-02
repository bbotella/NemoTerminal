// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command nemo-net runs exactly one network backend, under the supervision
// of a personal server. The only control channel is an inherited pipe pair.
// No command argument, process title or log contains enrollment information.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/internal/privatefile"
	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/feature/buildfeatures"
)

type object = map[string]any
type message struct {
	Type     string          `json:"type"`
	ID       uint64          `json:"id"`
	Name     string          `json:"name"`
	Dir      string          `json:"state_dir"`
	Endpoint string          `json:"data_endpoint"`
	Min      int             `json:"api_min_revision"`
	Max      int             `json:"api_revision"`
	Settings json.RawMessage `json:"settings"`
	Tunnel   string          `json:"tunnel"`
	Address  string          `json:"address"`
	Device   string          `json:"device_key"`
	Hostname string          `json:"hostname"`
	Token    string          `json:"token"`
	Error    *proto.Error    `json:"error"`
	Result   struct {
		Allow bool   `json:"allow"`
		Token string `json:"token"`
	} `json:"result"`
}

type service interface {
	start(*hub, message) error
	command(context.Context, message) (net.Conn, error)
	close()
}

var refused = errors.New("network operation unavailable")

type hub struct {
	ctx      context.Context
	stop     context.CancelFunc
	endpoint string
	output   *json.Encoder
	writer   sync.Mutex
	seq      atomic.Uint64
	mu       sync.Mutex
	incoming map[uint64]context.CancelFunc
	pending  map[uint64]chan message
	slots    chan struct{}
	relays   sync.WaitGroup
}

func main() {
	log.SetOutput(io.Discard)
	if buildfeatures.HasLogTail || buildfeatures.HasNetLog {
		fmt.Fprintln(os.Stderr, "build nemo-net with -tags ts_omit_logtail,ts_omit_netlog")
		os.Exit(2)
	}
	var in, out uintptr
	if _, e := fmt.Sscanf(os.Getenv("REX_PLUGIN_PIPES"), "%d,%d", &in, &out); e != nil || in < 3 || out < 3 || in == out {
		os.Exit(2)
	}
	r, w := os.NewFile(in, "input"), os.NewFile(out, "output")
	if r == nil || w == nil {
		os.Exit(2)
	}
	defer r.Close()
	defer w.Close()
	if serve(r, w, serviceFor) != nil {
		os.Exit(1)
	}
}

func serviceFor(name string) service {
	switch name {
	case "pair":
		return &pair{}
	case "tailscale":
		return &embedded{}
	case "tailnet":
		return &daemon{}
	}
	return nil
}

func serve(r io.Reader, w io.Writer, factory func(string) service) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 8192), 4<<20)
	var hello message
	if !lines.Scan() || json.Unmarshal(lines.Bytes(), &hello) != nil || hello.Type != "hello" || hello.Min > proto.APIRevision || hello.Max < 72 || hello.Endpoint == "" || privatefile.Dir(hello.Dir) != nil {
		return refused
	}
	clear(lines.Bytes())
	backend := factory(hello.Name)
	if backend == nil {
		return refused
	}
	ctx, stop := context.WithCancel(context.Background())
	h := &hub{ctx: ctx, stop: stop, endpoint: hello.Endpoint, output: json.NewEncoder(w), pending: make(map[uint64]chan message), incoming: make(map[uint64]context.CancelFunc), slots: make(chan struct{}, 1024)}
	defer backend.close()
	defer h.shutdown()
	h.send(object{"type": "welcome", "api_revision": min(proto.APIRevision, hello.Max), "version": "1"})
	// The backend starts listeners asynchronously, so the control reader is
	// available before the first callback or connection.
	if err := backend.start(h, hello); err != nil {
		h.send(object{"type": "net.status", "state": "error", "error": "network could not start"})
		return err
	}
	clear(hello.Settings)
	for lines.Scan() {
		var m message
		if json.Unmarshal(lines.Bytes(), &m) != nil {
			return refused
		}
		clear(lines.Bytes())
		switch m.Type {
		case "shutdown":
			return nil
		case "cancel":
			h.mu.Lock()
			cancel := h.incoming[m.ID]
			h.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		case "reply":
			h.mu.Lock()
			ch := h.pending[m.ID]
			delete(h.pending, m.ID)
			h.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		default:
			if m.ID == 0 {
				continue
			}
			h.mu.Lock()
			if h.incoming[m.ID] != nil || len(h.incoming) >= 128 {
				h.mu.Unlock()
				h.reply(m.ID, refused)
				continue
			}
			ctx, cancel := context.WithTimeout(h.ctx, 30*time.Second)
			h.incoming[m.ID] = cancel
			h.mu.Unlock()
			go h.run(ctx, cancel, backend, m)
		}
	}
	return lines.Err()
}

func (h *hub) send(m object) {
	h.writer.Lock()
	defer h.writer.Unlock()
	if h.output.Encode(m) != nil {
		h.stop()
	}
}
func (h *hub) reply(id uint64, err error) {
	m := object{"type": "reply", "id": id}
	if err == nil {
		m["result"] = object{}
	} else {
		m["error"] = proto.Errorf("block_unavailable", "network operation unavailable")
	}
	h.send(m)
}

func (h *hub) run(ctx context.Context, cancel context.CancelFunc, b service, m message) {
	c, err := b.command(ctx, m)
	var local net.Conn
	if c != nil && err == nil {
		local, err = h.stream(ctx, m.Token)
	}
	h.mu.Lock()
	delete(h.incoming, m.ID)
	h.mu.Unlock()
	cancel()
	h.reply(m.ID, err)
	if c == nil {
		return
	}
	defer c.Close()
	if err != nil {
		return
	}
	defer local.Close()
	h.bridge(c, local)
}

func (h *hub) call(ctx context.Context, m object) (message, error) {
	id := h.seq.Add(1)
	ch := make(chan message, 1)
	h.mu.Lock()
	if len(h.pending) >= 128 {
		h.mu.Unlock()
		return message{}, refused
	}
	h.pending[id] = ch
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.pending, id); h.mu.Unlock() }()
	m["id"] = id
	h.send(m)
	select {
	case <-ctx.Done():
		return message{}, ctx.Err()
	case msg := <-ch:
		if msg.Error != nil {
			return message{}, refused
		}
		return msg, nil
	}
}

func (h *hub) stream(ctx context.Context, token string) (net.Conn, error) {
	raw, e := base64.RawURLEncoding.Strict().DecodeString(token)
	if e != nil || len(raw) != 16 {
		return nil, refused
	}
	c, e := localipc.Dial(ctx, h.endpoint)
	if e != nil {
		return nil, e
	}
	if end, ok := ctx.Deadline(); ok {
		_ = c.SetWriteDeadline(end)
	}
	if n, e := c.Write(append([]byte{1}, raw...)); e != nil || n != 17 {
		c.Close()
		return nil, refused
	}
	_ = c.SetWriteDeadline(time.Time{})
	return c, nil
}

func (h *hub) accept(c net.Conn, who any) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	reply, e := h.call(ctx, object{"type": "net.accept", "caller": who, "timeout_ms": 10000})
	if e != nil {
		return
	}
	local, e := h.stream(ctx, reply.Result.Token)
	if e != nil {
		return
	}
	defer local.Close()
	cancel()
	h.bridge(c, local)
}

// Keep the userspace network alive while streams send their close
// notifications. Closing the network first can strand the remote client
// in a read even though it has already lost access on the server.
func (h *hub) shutdown() {
	h.mu.Lock()
	h.stop()
	h.mu.Unlock()
	done := make(chan struct{})
	go func() { h.relays.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}
}

func (h *hub) bridge(peer, local net.Conn) {
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		return
	}
	h.mu.Lock()
	if h.ctx.Err() != nil {
		h.mu.Unlock()
		return
	}
	h.relays.Add(1)
	h.mu.Unlock()
	defer h.relays.Done()
	defer peer.Close()
	fromPeer, fromLocal := make(chan struct{}), make(chan struct{})
	go func() { _, _ = io.Copy(local, peer); close(fromPeer) }()
	go func() { _, _ = io.Copy(peer, local); close(fromLocal) }()
	select {
	case <-h.ctx.Done():
	case <-fromLocal:
	case <-fromPeer:
		local.Close()
		return
	}

	// Revoke the local path immediately. Let TCP or TLS deliver EOF in
	// the opposite direction and receive a reply before closing the stack.
	local.Close()
	if half, ok := peer.(interface{ CloseWrite() error }); ok {
		_ = peer.SetDeadline(time.Now().Add(300 * time.Millisecond))
		if half.CloseWrite() == nil {
			select {
			case <-fromPeer:
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
}
