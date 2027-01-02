// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockplugin"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The manager mutex is never taken with Server.mu held. Startup and
// replacement can involve files and arbitrary external programs.
func (s *Server) loadPrograms(cfg *nlua.Config) {
	m := &s.programs
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || cfg != s.configState().current.Load() {
		return
	}
	wanted := cfg.ProgramPlugins()
	if m.items == nil {
		m.items = map[string]*program{}
	}
	changed := len(cfg.BlockTypes()) > 0 || s.programIndex().hasLua
	for name, pg := range m.items {
		if !slices.ContainsFunc(wanted, func(spec nlua.ProgramPlugin) bool { return reflect.DeepEqual(pg.spec, spec) }) {
			s.pauseProgram(pg, true)
			delete(m.items, name)
			changed = true
		}
	}
	for _, spec := range wanted {
		if m.items[spec.Name] != nil {
			continue
		}
		pg := &program{spec: spec}
		m.items[spec.Name] = pg
		changed = true
		if e := s.launchProgram(pg); e != nil {
			s.log.Warn("cannot start block plugin", "name", spec.Name, "error", e)
		}
	}
	if changed {
		s.publishPrograms()
	}
}

func (s *Server) programBlocks(name string) []*externalBlock {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []*externalBlock
	add := func(b *Block) {
		if x := b.external; x != nil && (name == "" || x.name == name) {
			list = append(list, x)
		}
	}
	for _, sess := range s.sessions {
		for _, b := range sess.allBlocks() {
			add(b)
		}
	}
	for _, b := range s.heldBlocks() {
		add(b)
	}
	return list
}

func (s *Server) launchProgram(pg *program) error {
	spec := pg.spec
	pg.reason = "plugin_crashed"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var dir string
	if s.cfg.StateDir != "" {
		dir = filepath.Join(s.cfg.StateDir, "plugins", "state", spec.Name)
	}
	// Plugin notifications are dispatched independently of the reader, so
	// callbacks cannot block the reply that another request is waiting for.
	inbound := make(chan json.RawMessage, 128)
	p, err := blockplugin.Start(ctx, blockplugin.Config{
		Name: spec.Name, Command: spec.Command, Env: spec.Env, Settings: spec.Settings,
		Save: s.snapDir != "", HostID: s.hostID, Version: s.cfg.Version, StateDir: dir,
		OnMessage: func(raw json.RawMessage) {
			select {
			case inbound <- raw:
			default:
			}
		},
	})
	if err != nil {
		return err
	}
	list, err := s.parseProgram(spec.Name, p)
	if err != nil {
		p.Close()
		return err
	}
	pg.creators, pg.proc, pg.reason = list, p, ""
	pg.starts++
	go s.watchProgram(pg, p, inbound)
	for _, x := range s.programBlocks(spec.Name) {
		for _, d := range list {
			if _, ok := d.flavors[x.b.Flavor]; ok {
				x.restore(p)
				break
			}
		}
	}
	return nil
}

func (s *Server) watchProgram(pg *program, p *blockplugin.Process, inbound <-chan json.RawMessage) {
	for {
		select {
		case msg := <-inbound:
			s.pluginNotification(p, msg)
		case <-p.Done():
			s.retryProgram(pg, p)
			return
		case <-s.stopped:
			return
		}
	}
}

func (s *Server) retryProgram(pg *program, p *blockplugin.Process) {
	m := &s.programs
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.items[pg.spec.Name] != pg || pg.proc != p {
		return
	}
	s.pauseProgram(pg, false)
	pg.reason = "plugin_crashed"
	s.publishPrograms()
	for pg.failures < 4 {
		pg.failures++
		failures := pg.failures
		m.mu.Unlock()
		select {
		case <-s.stopped:
		case <-time.After(time.Second << (failures - 1)):
		}
		m.mu.Lock()
		if m.closed || m.items[pg.spec.Name] != pg || pg.proc != nil || pg.failures != failures {
			return
		}
		if err := s.launchProgram(pg); err == nil {
			s.publishPrograms()
			return
		}
	}
	pg.reason = "plugin_gave_up"
	s.publishPrograms()
}

func (s *Server) pauseProgram(pg *program, save bool) {
	if pg.proc == nil {
		return
	}
	blocks := s.programBlocks(pg.spec.Name)
	if save {
		snapshotPrograms(blocks)
	}
	// Withdraw the process before running user code on the way out.
	old := pg.proc
	pg.proc = nil
	pg.reason = "plugin_restarting"
	s.publishPrograms()
	for _, x := range blocks {
		x.suspend(old)
	}
	old.Close()
}

func (s *Server) restartProgram(name string) (bool, *proto.Error) {
	m := &s.programs
	m.mu.Lock()
	defer m.mu.Unlock()
	pg := m.items[name]
	if pg == nil || m.closed {
		return false, nil
	}
	pg.failures = 0
	s.pauseProgram(pg, true)
	err := s.launchProgram(pg)
	s.publishPrograms()
	if err != nil {
		return true, proto.Errorf("block_unavailable", "failed to start plugin %q: %v", name, err)
	}
	return true, nil
}

func (s *Server) stopPrograms() {
	m := &s.programs
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	var live []*blockplugin.Process
	for _, pg := range m.items {
		if pg.proc != nil {
			live = append(live, pg.proc)
		}
	}
	done := make(chan struct{}, len(live))
	for _, p := range live {
		go func() { p.Close(); done <- struct{}{} }()
	}
	for range live {
		<-done
	}
}

func (s *Server) restorePrograms() {
	for _, x := range s.programBlocks("") {
		if d := s.programIndex().flavors[x.b.Flavor]; d != nil && d.plugin == x.name && d.proc != nil {
			x.restore(d.proc)
		}
	}
}

func snapshotPrograms(blocks []*externalBlock) {
	if len(blocks) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan struct{}, len(blocks))
	for _, x := range blocks {
		go func() { x.snapshot(ctx); done <- struct{}{} }()
	}
	for range blocks {
		<-done
	}
}

func (x *externalBlock) snapshot(ctx context.Context) {
	p := x.proc.Load()
	if p == nil || x.path == "" {
		return
	}
	x.snapshotMu.Lock()
	defer x.snapshotMu.Unlock()
	if p != x.proc.Load() || ctx.Err() != nil {
		return
	}
	base := filepath.Dir(x.path)
	if err := os.MkdirAll(base, 0700); err != nil {
		return
	}
	stage, err := os.MkdirTemp(base, "snapshot-")
	if err != nil {
		return
	}
	defer os.RemoveAll(stage)
	_, e := p.Call(ctx, map[string]any{"type": "block.snapshot", "block_id": x.b.ID, "dir": stage, "timeout_ms": 10000})
	if e != nil {
		return
	}
	// Keep the last complete snapshot when a replacement fails.
	backup := stage + ".previous"
	prior := os.Rename(x.path, backup)
	if prior != nil && !os.IsNotExist(prior) {
		return
	}
	if os.Rename(stage, x.path) != nil {
		if prior == nil {
			_ = os.Rename(backup, x.path)
		}
		return
	}
	if prior == nil {
		_ = os.RemoveAll(backup)
	}
}

func (x *externalBlock) restore(p *blockplugin.Process) {
	x.snapshotMu.Lock()
	if x.closed.Load() {
		x.snapshotMu.Unlock()
		return
	}
	if err := x.create(p, nil, true); err != nil {
		x.snapshotMu.Unlock()
		x.s.log.Warn("could not restore plugin block", "name", x.name, "error", err.Code)
		return
	}
	x.snapshotMu.Unlock()
	s := x.s
	s.mu.Lock()
	if x.closed.Load() {
		s.mu.Unlock()
		go closeProgramBlock(p, x.b.ID)
		return
	}
	x.seq = 0
	x.proc.Store(p)
	x.announce()
	s.mu.Unlock()
	if x.b.term != nil {
		go x.ensureTerminal()
	}
}

func (s *Server) pluginNotification(p *blockplugin.Process, data json.RawMessage) {
	var m struct {
		Type    string
		Name    string
		ID      string `json:"block_id"`
		Payload json.RawMessage
	}
	if json.Unmarshal(data, &m) != nil || m.Type != "block.emit" || m.Name == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if b, _ := findAnyBlock(sess, m.ID); b != nil && b.external != nil && b.external.proc.Load() == p {
			s.emitBlock(sess, b, m.Name, m.Payload)
			return
		}
	}
}
