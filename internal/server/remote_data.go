// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

type relayStream struct{ cancel context.CancelFunc }

// dropStreams is called with Server.mu held. nil drops every attachment.
func (r *remoteBlock) dropStreams(c *conn) {
	for stream, owner := range r.streams {
		if c == nil || owner == c {
			stream.cancel()
		}
	}
}

// A data ticket belongs to a single hop. Open a second stream on the
// existing authenticated control connection and carry the far snapshot
// and its in-band event nonce unchanged. Use bounded writes and no queue.
func (r *remoteBlock) serve(parent context.Context, ws *websocket.Conn, tk *ticket, sub string) {
	ctx, cancel := context.WithCancel(parent)
	stream := &relayStream{cancel}
	defer cancel()
	defer ws.CloseNow()
	s := r.group.s
	s.mu.Lock()
	sess, _ := s.session(tk.sessionID)
	valid := sess != nil && sess.clients[tk.client] && !r.gone && !r.closing.Load() && r.group.blocks[r.id] != nil
	if tk.remote != nil {
		valid = valid && sub == proto.DataBytes && tk.remote.peer == r.group.client && !s.cfg.NoFS
	}
	if !valid || s.stopping || !s.devicePolicy.Remote.Allowed {
		s.mu.Unlock()
		_ = ws.Write(ctx, websocket.MessageBinary, []byte{proto.DataReject, proto.RejectTicket})
		return
	}
	if r.streams == nil {
		r.streams = map[*relayStream]*conn{}
	}
	r.streams[stream] = tk.client
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(r.streams, stream); s.mu.Unlock() }()
	handshake, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	var far *clientcore.DataConn
	var err error
	if x := tk.remote; x != nil {
		ws.SetReadLimit(proto.MaxMessageBytes * 16)
		if x.ticket != "" {
			far, err = x.peer.OpenBytes(handshake, x.ticket)
		} else {
			far, err = x.peer.OpenData(handshake, r.group.id, r.id, x.ref, sub)
		}
	} else {
		c, e := r.peer(handshake)
		if e != nil {
			_ = ws.Write(ctx, websocket.MessageBinary, []byte{proto.DataReject, proto.RejectTicket})
			return
		}
		far, err = c.OpenData(handshake, r.group.id, r.id, tk.dataRef, sub)
	}
	done()
	if err != nil {
		_ = ws.Write(ctx, websocket.MessageBinary, []byte{proto.DataReject, proto.RejectSubprotocol})
		return
	}
	defer far.WS().CloseNow()
	if tk.remote != nil {
		// Byte transfers use a distinct ticket on each hop.
		far.Accept.Nonce = tk.nonce
	}
	if err := ws.Write(ctx, websocket.MessageBinary, far.Accept.Marshal()); err != nil {
		return
	}
	doneCopy := make(chan error, 2)
	copyMessages := func(dst, src *websocket.Conn) {
		for {
			kind, data, err := src.Read(ctx)
			if err == nil {
				write, stop := context.WithTimeout(ctx, 20*time.Second)
				err = dst.Write(write, kind, data)
				stop()
			}
			if err != nil {
				doneCopy <- err
				return
			}
		}
	}
	go copyMessages(ws, far.WS())
	go copyMessages(far.WS(), ws)
	first := <-doneCopy
	if websocket.CloseStatus(first) == websocket.StatusNormalClosure {
		_ = ws.Close(websocket.StatusNormalClosure, "")
		_ = far.Close()
	}
	cancel()
	<-doneCopy
}
