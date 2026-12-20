// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

// Server plugins (TUI-PLUG-001, -002): internal/lua loads them with
// init.lua; the server hands them its events and offers their finder
// sources and their state through nemo's own methods.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Nemo's own plugin methods.
const (
	PluginListMethod  = "nemo.plugin.list"
	FinderListMethod  = "nemo.finder.list"
	FinderItemsMethod = "nemo.finder.items"
)

func init() {
	nemoMethods[PluginListMethod] = (*Server).mPluginList
	nemoMethods[FinderListMethod] = (*Server).mFinderList
	nemoMethods[FinderItemsMethod] = (*Server).mFinderItems
}

// pluginConns are the connections plugins' event handlers call the API
// as, by server and plugin: never connected, so nothing is sent to them,
// and watching every session, so that no attach is needed.
var pluginConns sync.Map // *Server → *sync.Map (name → *conn)

func (s *Server) pluginConn(name string) *conn {
	v, _ := pluginConns.LoadOrStore(s, &sync.Map{})
	m := v.(*sync.Map)
	if c, ok := m.Load(name); ok {
		return c.(*conn)
	}
	c := &conn{srv: s, id: proto.NewID("client"), watch: "all", closed: true,
		info: proto.ClientInfo{Kind: "plugin", Name: name, Platform: "server"}}
	actual, _ := m.LoadOrStore(name, c)
	return actual.(*conn)
}

func (s *Server) pluginCaller(name string) nlua.Caller { return pluginCaller{s, name} }

// pluginCaller is a plugin handler's API caller. While one of its calls
// runs, the plugin hears no events, so that a handler is never handed
// what its own calls caused (a window_created handler that opens a tab
// would run for ever).
type pluginCaller struct {
	s    *Server
	name string
}

// pluginBusy counts the API calls each plugin's handlers have running,
// by server (guarded by Server.mu).
var pluginBusy sync.Map // *Server → map[string]int

func (pc pluginCaller) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	s := pc.s
	s.mu.Lock()
	v, _ := pluginBusy.LoadOrStore(s, map[string]int{})
	busy := v.(map[string]int)
	busy[pc.name]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if busy[pc.name]--; busy[pc.name] <= 0 {
			delete(busy, pc.name)
		}
		s.mu.Unlock()
	}()
	return inprocCaller{s, s.pluginConn(pc.name)}.Call(ctx, method, payload)
}

// pluginEvent hands an event frame to the plugins that handle events.
// Called with s.mu held: the handlers run later, on their own goroutines.
func (s *Server) pluginEvent(ev any) {
	cs, ok := configStates.Load(s)
	if !ok {
		return
	}
	good := cs.(*configState).current.Load()
	if good == nil || !good.HasEventHandlers() {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	var busy map[string]int
	if v, ok := pluginBusy.Load(s); ok {
		busy = v.(map[string]int)
	}
	good.DispatchEvent(raw, s.pluginCaller, func(name string) bool { return busy[name] > 0 })
}

func (s *Server) mPluginList(c *conn, payload json.RawMessage) (any, *proto.Error) {
	if err := decode(payload, &struct{}{}); err != nil {
		return nil, err
	}
	good, _, _ := s.configState().snapshot()
	return map[string]any{"plugins": good.PluginList()}, nil
}

func (s *Server) mFinderList(c *conn, payload json.RawMessage) (any, *proto.Error) {
	if err := decode(payload, &struct{}{}); err != nil {
		return nil, err
	}
	good, _, _ := s.configState().snapshot()
	out := []map[string]string{}
	for _, f := range good.Finders {
		out = append(out, map[string]string{"name": f.Name, "title": f.Title})
	}
	return map[string]any{"finders": out}, nil
}

func (s *Server) mFinderItems(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Name      string `json:"name"`
		Query     string `json:"query"`
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, proto.Errorf("bad_request", "input: validating: name is required")
	}
	good, _, _ := s.configState().snapshot()
	actx := nlua.ActionContext{SessionID: req.SessionID, BlockID: req.BlockID, ClientID: c.id, Origin: "api"}
	items, err := good.FinderItems(context.Background(), req.Name, req.Query, actx, inprocCaller{s, c})
	if err != nil {
		if errors.Is(err, nlua.ErrNoAction) {
			return nil, proto.Errorf("not_found", "no finder source is named %q", req.Name)
		}
		return nil, proto.Errorf("internal", "%s", err.Error())
	}
	return map[string]any{"items": items}, nil
}
