// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type openRequest struct {
	SessionID string `json:"session_id"`
	Opener    string
	Direction *string
	Items     []blockui.Item
	Index     int
	With      string
}

type opener struct {
	flavor string
	many   bool
	score  int
}

func (h opener) selectItems(items []blockui.Item, index int) ([]blockui.Item, int) {
	if h.many {
		return items, index
	}
	return items[index : index+1], 0
}

type openClaim struct {
	Types []string
	Many  bool
	Rank  string
}

func (s *Server) openers(cfg *nlua.Config, media, with string) []opener {
	var list []opener
	preferred := cfg.OpenHandler(media)
	family, _, _ := strings.Cut(media, "/")
	for flavor, d := range s.programIndex().flavors {
		if d.methods["open"] == nil || with != "" && with != flavor {
			continue
		}
		var claims []openClaim
		_ = json.Unmarshal(d.flavors[flavor].Open, &claims)
		best := opener{flavor: flavor}
		for _, c := range claims {
			score := 0
			for _, typ := range c.Types {
				switch strings.ToLower(typ) {
				case media:
					score = max(score, 30)
				case family + "/*":
					score = max(score, 20)
				case "*/*":
					score = max(score, 10)
				}
			}
			if c.Rank == "fallback" && score > 0 {
				score /= 10
			}
			if with == flavor || preferred == flavor {
				score += 100
			}
			if score > best.score {
				best.score = score
				best.many = c.Many
			}
		}
		if best.score > 0 {
			list = append(list, best)
		}
	}
	if with == "" || with == ViewerFlavor {
		score := 1
		if preferred == ViewerFlavor {
			score = 150
		}
		list = append(list, opener{ViewerFlavor, true, score})
	}
	slices.SortFunc(list, func(a, b opener) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.flavor, b.flavor)
	})
	return list
}

// Resolve the opener once. A slow handler must not cause items to open
// beside a different pane when focus moves in the meantime.
func (s *Server) openAnchor(r *openRequest) (string, *proto.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, e := s.session(r.SessionID)
	if e != nil {
		return "", e
	}
	dir := "horizontal"
	if r.Direction != nil {
		dir = *r.Direction
		if dir != "horizontal" && dir != "vertical" {
			return "", proto.Errorf("bad_request", "invalid direction")
		}
	}
	if r.Opener == "" {
		w := sess.activeWindow()
		if w == nil {
			return dir, nil
		}
		r.Opener = w.Focused
	}
	b, w := findAnyBlock(sess, r.Opener)
	if b == nil {
		return "", blockNotFound(r.Opener)
	}
	if w == nil {
		return "", errNotInWindow(r.Opener)
	}
	if r.Direction == nil && b.term != nil {
		cols, rows := b.term.size()
		cw, ch := b.term.cellSize()
		if int64(cols)*int64(cw) <= int64(rows)*int64(ch) {
			dir = "vertical"
		}
	}
	return dir, nil
}

func (s *Server) mOpenItems(c *conn, raw json.RawMessage) (any, *proto.Error) {
	var r openRequest
	if e := decode(raw, &r); e != nil {
		return nil, e
	}
	if s.cfg.NoFS {
		return nil, proto.Errorf("refused", "file access is disabled")
	}
	if e := blockui.ValidateItems(r.Items, r.Index); e != nil {
		return nil, e
	}
	for i, item := range r.Items {
		if item.HostID != "" && item.HostID != s.hostID {
			return nil, proto.Errorf("refused", "item belongs to a different host")
		}
		if item.Name == "" {
			r.Items[i].Name = filepath.Base(item.Path)
		}
	}
	dir, e := s.openAnchor(&r)
	if e != nil {
		return nil, e
	}
	item, err := blockui.Inspect(r.Items[r.Index].Path)
	if err != nil {
		return nil, blockui.FileErr(err)
	}
	item.Modified = ""
	r.Items[r.Index] = item
	cfg := s.configState().current.Load()
	list := s.openers(cfg, item.MIME, r.With)
	if len(list) == 0 {
		return nil, proto.Errorf("not_supported", "blocks of flavor %q do not open items", r.With)
	}
	for _, handler := range list {
		items, index := handler.selectItems(r.Items, r.Index)
		opts := rawJSON(o("items", items, "index", index))
		if handler.flavor == ViewerFlavor {
			layout := o("block", o("flavor", ViewerFlavor, "options", opts))
			var reply any
			if r.Opener == "" {
				reply, e = s.mNewWindow(c, rawJSON(o("session_id", r.SessionID, "layout", layout, "focus", true)))
			} else {
				reply, e = s.mNewSplit(c, rawJSON(o("session_id", r.SessionID, "anchor_id", r.Opener, "layout", layout, "direction", dir, "side", "after", "focus", true)))
			}
			if e != nil {
				return nil, e
			}
			var result struct {
				BlockIDs []string `json:"block_ids"`
				Revision int64
			}
			if json.Unmarshal(rawJSON(reply), &result) != nil || len(result.BlockIDs) != 1 {
				return nil, proto.Errorf("internal", "cannot identify the opened block")
			}
			return o("block_id", result.BlockIDs[0], "flavor", ViewerFlavor, "mime", item.MIME, "revision", result.Revision), nil
		}
		reply, perr, retry := s.openProgramItems(c, r, dir, handler.flavor, opts)
		if !retry || r.With != "" {
			return reply, perr
		}
	}
	return nil, proto.Errorf("not_supported", "no block accepted these items")
}

// Stage a plugin block without a window. Only place it once its open
// handler accepts the request. Recheck the target after both slow calls.
func (s *Server) openProgramItems(c *conn, r openRequest, dir, flavor string, opts json.RawMessage) (any, *proto.Error, bool) {
	s.mu.Lock()
	sess, e := s.session(r.SessionID)
	if e != nil {
		s.mu.Unlock()
		return nil, e, false
	}
	if e := s.reserveBlocks(1); e != nil {
		s.mu.Unlock()
		return nil, e, false
	}
	b, e := s.newBlockOf(c, sess, flavor, "", nil, true)
	s.reservedBlocks--
	if e != nil {
		s.mu.Unlock()
		return nil, e, true
	}
	x := b.external
	if x == nil {
		b.end()
		s.mu.Unlock()
		return nil, proto.Errorf("block_unavailable", "handler changed"), true
	}
	sess.Detached = append(sess.Detached, b)
	s.announceBlocks(sess, c, []*Block{b})
	s.mu.Unlock()
	p := x.proc.Load()
	if p == nil {
		e = proto.Errorf("block_unavailable", "plugin is unavailable")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		msg := map[string]any{"type": "block.call", "method": "open", "timeout_ms": 5000, "block_id": b.ID, "args": opts}
		if c != nil {
			msg["caller"] = pluginActor(c)
		}
		_, e = p.Call(ctx, msg)
		cancel()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, _ := s.session(sess.ID); current != sess || !slices.Contains(sess.Detached, b) {
		return nil, proto.Errorf("conflict", "session changed while opening"), false
	}
	if e != nil || x.proc.Load() != p {
		s.closeBlock(sess, nil, b, "request")
		if e == nil {
			e = proto.Errorf("block_unavailable", "handler restarted")
		}
		return nil, e, true
	}
	var w *Window
	if r.Opener == "" {
		if len(sess.Windows) >= s.windowLimit() {
			s.closeBlock(sess, nil, b, "request")
			return nil, errWindowCap(s.windowLimit(), "opening another"), false
		}
		w = newWindow(sess, "", &Node{Block: b})
		sess.Windows = append(sess.Windows, w)
		s.emit(sess, "window_created", o("window_id", w.ID, "label", w.Label))
	} else {
		_, w = findBlock(sess, r.Opener)
		if w == nil {
			s.closeBlock(sess, nil, b, "request")
			return nil, errNotInWindow(r.Opener), false
		}
		if n, limit := len(w.blocks())+1, s.paneLimit(); n > limit {
			s.closeBlock(sess, nil, b, "request")
			return nil, errPaneCap(w.ID, n, limit), false
		}
		insertBeside(w.find(r.Opener), b, dir, "after", .5)
	}
	sess.Detached = slices.DeleteFunc(sess.Detached, func(other *Block) bool { return other == b })
	b.win = w
	s.setFocus(sess, w, b)
	rev := s.bump(sess)
	s.noteFocus(c, sess)
	return o("block_id", b.ID, "flavor", flavor, "mime", r.Items[r.Index].MIME, "revision", rev), nil, false
}
