// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Never expose a host's stream grant as a local one. The local capability
// is scoped and consumed by the ordinary ticket and drag/drop machinery.
// Its far half is valid only on the hop that returned it.
type remoteTransfer struct {
	peer   *clientcore.Conn
	ticket string
	ref    string
}

func (r *remoteBlock) method(c *conn, sid string, b *Block, name string, payload json.RawMessage) (any, *proto.Error) {
	s := r.group.s
	if b.Creator != TerminalCreator && b.Creator != FSCreator && b.Creator != ViewerCreator {
		return r.forward("block.method", payload)
	}
	switch name {
	case "drag", "drop", "upload_begin", "download_begin", "list_dir":
		if s.cfg.NoFS {
			return nil, proto.Errorf("refused", "file access is disabled")
		}
	default:
		return r.forward("block.method", payload)
	}
	raw, peer, e := r.request("block.method", payload)
	if e != nil {
		return nil, e
	}
	if name == "list_dir" {
		return raw, nil
	}
	fields := readFields(raw)
	if fields == nil {
		return nil, proto.Errorf("block_unavailable", "invalid transfer response")
	}
	if name == "upload_begin" || name == "download_begin" {
		var ref string
		_ = json.Unmarshal(readFields(readFields(payload)["args"])["ref"], &ref)
		return r.localTicket(c, sid, b, peer, fields, ref)
	}
	key := "items"
	if name == "drop" {
		key = "send"
	}
	if fields[key] == nil {
		return raw, nil
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(fields[key], &items) != nil {
		return nil, proto.Errorf("block_unavailable", "invalid transfer list")
	}
	for _, it := range items {
		if it["ref"] == nil {
			continue
		}
		var ref string
		if json.Unmarshal(it["ref"], &ref) != nil || ref == "" {
			return nil, proto.Errorf("block_unavailable", "invalid transfer reference")
		}
		x := &itemTransfer{remote: &remoteTransfer{peer: peer, ref: ref}, upload: name == "drop"}
		local := s.prepareItem(c, sid, b, x)
		if local == "" {
			return nil, proto.Errorf("conflict", "cannot reserve a file transfer")
		}
		it["ref"] = rawJSON(local)
	}
	fields[key] = rawJSON(items)
	return fields, nil
}

func (r *remoteBlock) localTicket(c *conn, sid string, b *Block, peer *clientcore.Conn, fields reqFields, ref string) (any, *proto.Error) {
	var remote string
	if json.Unmarshal(fields["ticket"], &remote) != nil || remote == "" {
		return nil, proto.Errorf("block_unavailable", "missing file transfer ticket")
	}
	var ttl int64
	if json.Unmarshal(fields["expires_in_ms"], &ttl) != nil || ttl <= 0 {
		ttl = ticketLifetime.Milliseconds()
	}
	ttl = min(ttl, ticketLifetime.Milliseconds())
	s := r.group.s
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, e := s.session(sid)
	if e != nil {
		return nil, e
	}
	if !sess.clients[c] || r.closing.Load() || r.group.blocks[r.id] != b || r.group.client != peer || !s.devicePolicy.Remote.Allowed {
		return nil, proto.Errorf("block_unavailable", "file transfer is no longer available")
	}
	t := s.newTicket(c, sess, b.ID, ref, proto.DataBytes)
	t.expires = time.Now().Add(time.Duration(ttl) * time.Millisecond)
	t.remote = &remoteTransfer{peer: peer, ticket: remote}
	fields["ticket"] = rawJSON(t.value)
	fields["expires_in_ms"] = rawJSON(ttl)
	return t.withGrant(fields, ttl), nil
}
