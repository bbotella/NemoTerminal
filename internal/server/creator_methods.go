// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	apispec "github.com/bbotella/NemoTerminal/spec/api"
)

// creatorMethod answers a block method called by its full name,
// CREATOR.METHOD, with {session_id, block_id, args} (LUA-CALL-003). This is
// how rex.block.call and block handles reach a block. ok is false when
// method does not start with a known block type, so the caller reports an
// unknown method as before.
func (s *Server) creatorMethod(c *conn, method string, payload json.RawMessage) (out any, perr *proto.Error, ok bool) {
	i := strings.LastIndexByte(method, '.')
	if i <= 0 {
		return nil, nil, false
	}
	creator, name := method[:i], method[i+1:]
	custom, defined := s.pluginMethod(creator, name)
	if !custom && !knownCreators()[creator] {
		return nil, nil, false
	}
	if !defined && !creatorDefines(creator, name) {
		return nil, proto.Errorf("method_not_found", "method not found: %q", name), true
	}
	// TREE-ATTACH-001: like block.method, the caller must be attached; the
	// router checked that before the method was looked up (TREE-ID-002).
	var req struct {
		SessionID string          `json:"session_id"`
		BlockID   string          `json:"block_id"`
		Args      json.RawMessage `json:"args"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err, true
	}
	if req.BlockID == "" {
		return nil, proto.Errorf("bad_request", "block_id is required"), true
	}
	s.mu.Lock()
	_, b, _, perr := s.lookupBlock(blockReq{SessionID: req.SessionID, BlockID: req.BlockID})
	s.mu.Unlock()
	if perr != nil {
		return nil, perr, true
	}
	if b.Creator != creator {
		return nil, proto.Errorf("conflict", "%s is for %s blocks, but block %s is a %s block", method, creator, b.ID, b.Creator), true
	}
	fwd, err := json.Marshal(map[string]any{"session_id": req.SessionID, "block_id": req.BlockID, "method": name, "args": req.Args})
	if err != nil {
		return nil, proto.Errorf("bad_request", "invalid request: %v", err), true
	}
	out, perr = s.mBlockMethod(c, fwd)
	return out, perr, true
}

// creatorDefines reports whether the block type defines method, as
// spec/api/blocks records it.
func creatorDefines(creator, method string) bool {
	if method == "" || strings.HasPrefix(method, "_") {
		return false
	}
	_, err := fs.Stat(apispec.FS, path.Join("blocks", creator, method+".json"))
	return err == nil
}
