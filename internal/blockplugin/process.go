// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockplugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The plugin protocol is a pair of dedicated newline-delimited control
// pipes. Neither stdout nor stderr is a control channel. A plugin that
// blocks, exits or sends an oversized message can affect its own blocks
// but never stalls a server event broadcaster.
const maxMessage = 4 << 20
const minRevision = 72

type Config struct {
	Name, StateDir, Version, HostID string
	Command                         []string
	Env                             map[string]string
	Settings                        any
	Save                            bool
	OnMessage                       func(json.RawMessage)
}

type Welcome struct {
	Type     string            `json:"type"`
	Revision int               `json:"api_revision"`
	Version  string            `json:"version"`
	Creators []json.RawMessage `json:"creators"`
}

type message struct {
	Type   string          `json:"type"`
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *proto.Error    `json:"error"`
}

type Process struct {
	Welcome             Welcome
	PID                 int
	Scratch             string
	cmd                 *exec.Cmd
	socket              net.Listener
	writer, reader      *os.File
	stop                sync.Once
	done, wait, cleaned chan struct{}
	hello               chan json.RawMessage
	outgoing            chan []byte
	next                atomic.Uint64
	mu                  sync.Mutex
	pending             map[uint64]chan message
	streams             map[string]chan net.Conn
	active              map[net.Conn]bool
	onMessage           func(json.RawMessage)
}

func Start(ctx context.Context, c Config) (*Process, error) {
	if len(c.Command) == 0 {
		return nil, errors.New("missing plugin command")
	}
	scratch, err := os.MkdirTemp("", "nemo-plugin-")
	if err != nil {
		return nil, err
	}
	if localipc.Network == "unix" && len(scratch) > 91 {
		_ = os.Remove(scratch)
		scratch, err = os.MkdirTemp("/tmp", "nemo-plugin-")
		if err != nil {
			return nil, err
		}
	}
	ready := false
	defer func() {
		if !ready {
			_ = os.RemoveAll(scratch)
		}
	}()
	state := c.StateDir
	if state == "" {
		state = filepath.Join(scratch, "state")
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return nil, err
	}
	sock := filepath.Join(scratch, "io.sock")
	if localipc.Network == "npipe" {
		sock = localipc.Address(scratch)
	}
	ln, err := localipc.Listen(sock)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ready {
			_ = ln.Close()
		}
	}()
	input, tx, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	defer func() {
		if !ready {
			_ = tx.Close()
		}
	}()
	rx, output, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer output.Close()
	defer func() {
		if !ready {
			_ = rx.Close()
		}
	}()
	cmd := exec.Command(c.Command[0], c.Command[1:]...)
	cmd.Env = os.Environ()
	for k, v := range c.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if err := startChild(cmd, input, output); err != nil {
		return nil, fmt.Errorf("could not start plugin %q: %w", c.Name, err)
	}
	p := &Process{
		PID:       cmd.Process.Pid,
		Scratch:   scratch,
		cmd:       cmd,
		socket:    ln,
		writer:    tx,
		reader:    rx,
		done:      make(chan struct{}),
		wait:      make(chan struct{}),
		cleaned:   make(chan struct{}),
		hello:     make(chan json.RawMessage, 1),
		outgoing:  make(chan []byte, 128),
		pending:   make(map[uint64]chan message),
		streams:   make(map[string]chan net.Conn),
		active:    make(map[net.Conn]bool),
		onMessage: c.OnMessage,
	}
	ready = true
	// Close our copies immediately, including when a child exits before
	// delivering its welcome. Otherwise EOF cannot reach the reader.
	_ = input.Close()
	_ = output.Close()
	go func() {
		_ = cmd.Wait()
		close(p.wait)
		p.abort()
		_ = os.RemoveAll(scratch)
		close(p.cleaned)
	}()
	go p.writeLoop()
	go p.readLoop()
	go p.acceptLoop()
	hello := map[string]any{
		"type":             "hello",
		"name":             c.Name,
		"api_revision":     proto.APIRevision,
		"api_min_revision": minRevision,
		"rex_version":      c.Version,
		"state_dir":        state,
		"scratch_dir":      scratch,
		"host_id":          c.HostID,
		"sessions_saved":   c.Save,
		"data_endpoint":    sock,
	}
	if c.Settings != nil {
		hello["settings"] = c.Settings
	}
	p.Send(hello)
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case <-p.done:
		err = errors.New("plugin exited during startup")
	case data := <-p.hello:
		var w Welcome
		if json.Unmarshal(data, &w) != nil || w.Type != "welcome" || w.Revision < minRevision || w.Revision > proto.APIRevision {
			err = errors.New("plugin did not negotiate a compatible revision")
		} else {
			p.Welcome = w
			return p, nil
		}
	}
	p.abort()
	<-p.cleaned
	return nil, err
}

func (p *Process) Done() <-chan struct{} { return p.done }

func (p *Process) abort() {
	p.stop.Do(func() {
		close(p.done)
		_ = p.socket.Close()
		p.mu.Lock()
		for c := range p.active {
			_ = c.Close()
		}
		p.mu.Unlock()
		select {
		case <-p.wait:
		default:
			killChild(p.cmd.Process)
		}
		_ = p.reader.Close()
		_ = p.writer.Close()
	})
}

func (p *Process) Close() {
	p.Send(map[string]any{"type": "shutdown", "grace_ms": 1000})
	select {
	case <-p.wait:
	case <-time.After(time.Second):
		p.abort()
		<-p.wait
	}
	p.abort()
	<-p.cleaned
}

func (p *Process) writeLoop() {
	defer p.abort()
	for {
		select {
		case b := <-p.outgoing:
			if _, err := p.writer.Write(b); err != nil {
				return
			}
		case <-p.done:
			return
		}
	}
}

func (p *Process) readLoop() {
	defer p.abort()
	scan := bufio.NewScanner(p.reader)
	scan.Buffer(make([]byte, 8192), maxMessage)
	first := true
	for scan.Scan() {
		data := scan.Bytes()
		if first {
			first = false
			p.hello <- append(json.RawMessage(nil), data...)
			continue
		}
		// Events have their own payload types, including a textual error
		// on a network status. Only a reply carries a structured RPC error.
		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			return
		}
		if envelope.Type != "reply" {
			if p.onMessage != nil {
				p.onMessage(append(json.RawMessage(nil), data...))
			}
			continue
		}
		var msg message
		if json.Unmarshal(data, &msg) != nil {
			return
		}
		p.mu.Lock()
		ch := p.pending[msg.ID]
		delete(p.pending, msg.ID)
		p.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

// Send never blocks on a child. A full event queue is a failed
// connection: recovery is preferable to silently losing ownership events.
func (p *Process) Send(v any) bool {
	b, err := json.Marshal(v)
	if err != nil || len(b) >= maxMessage {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
	}
	select {
	case p.outgoing <- append(b, '\n'):
		return true
	default:
		go p.abort()
		return false
	}
}

// Call takes ownership of m. The request id is private to this process.
func (p *Process) Call(ctx context.Context, m map[string]any) (json.RawMessage, *proto.Error) {
	id := p.next.Add(1)
	m["id"] = id
	ch := make(chan message, 1)
	p.mu.Lock()
	if len(p.pending) >= 256 {
		p.mu.Unlock()
		return nil, proto.Errorf("block_unavailable", "plugin is busy")
	}
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	if !p.Send(m) {
		return nil, proto.Errorf("block_unavailable", "plugin is unavailable")
	}
	select {
	case result := <-ch:
		if e := result.Error; e != nil {
			if e.Code == "" {
				e.Code = "internal"
			}
			if e.Status == 0 {
				e.Status = proto.StatusOf(e.Code)
			}
			return nil, e
		}
		if len(result.Result) == 0 {
			return json.RawMessage("{}"), nil
		}
		return result.Result, nil
	case <-ctx.Done():
		p.Send(map[string]any{"type": "cancel", "id": id, "cause": "abandoned"})
		return nil, proto.Errorf("block_unavailable", "plugin call: %v", ctx.Err())
	case <-p.done:
		return nil, proto.Errorf("block_unavailable", "plugin process stopped")
	}
}
