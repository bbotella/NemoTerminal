// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// covers: DATA-ISSUED-001
func TestIssuedTickets(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("stream", cmdBlock("/bin/cat"))
	bid := cr.InitialWindows[0].BlockIDs[0]
	r, _ := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"other","name":"relay"},"api_revision":77}`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type issued struct {
		Ticket  string
		Ref     string `json:"data_ref_id"`
		Sub     string `json:"subprotocol"`
		Nonce   string `json:"channel_nonce"`
		Expires int64  `json:"expires_in_ms"`
	}
	var reply struct {
		Payload struct {
			Ticket  string
			Expires int64 `json:"expires_in_ms"`
		}
		Error  *proto.Error
		Grants []issued `json:"issued_tickets"`
	}
	send := func(method string, args any, forwarded bool) {
		t.Helper()
		r.n++
		id := "stream-" + strconv.Itoa(r.n)
		msg := o("type", "request", "method", method, "id", id, "payload", args)
		if forwarded {
			msg = append(msg, kv{"forwarded_for", proto.NewID("client")})
		}
		buf, _ := json.Marshal(msg)
		if e := r.ws.Write(ctx, websocket.MessageText, buf); e != nil {
			t.Fatal(e)
		}
		for {
			_, buf, e := r.ws.Read(ctx)
			if e != nil {
				t.Fatal(e)
			}
			var head struct{ ID string }
			if json.Unmarshal(buf, &head) != nil || head.ID != id {
				continue
			}
			reply.Error = nil
			reply.Grants = nil
			reply.Payload.Ticket = ""
			if err := json.Unmarshal(buf, &reply); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	term := o("session_id", cr.SessionID, "block_id", bid, "data_ref_id", proto.DataRefTerminal, "subprotocol", proto.DataTerminalNemo)
	send("data.connect", term, true)
	if reply.Error == nil || len(reply.Grants) != 0 {
		t.Fatal("forwarding must not confer attachment")
	}
	rawCall(t, r, "session.attach", o("session_id", cr.SessionID))
	send("data.connect", term, false)
	if reply.Error != nil || len(reply.Grants) != 0 || reply.Payload.Ticket == "" {
		t.Fatal("ordinary connection received relay metadata or no ticket")
	}
	check := func(ref, sub string) {
		t.Helper()
		if reply.Error != nil || len(reply.Grants) != 1 {
			t.Fatalf("%s: %v, got %d grants", sub, reply.Error, len(reply.Grants))
		}
		g := reply.Grants[0]
		if g.Ticket == "" || g.Ticket != reply.Payload.Ticket || g.Ref != ref || g.Sub != sub || g.Expires <= 0 || g.Expires != reply.Payload.Expires {
			t.Fatalf("inconsistent %s grant", sub)
		}
		d, err := clientcore.DialData(ctx, ts.ep, g.Ticket, sub)
		if err != nil {
			t.Fatal(err)
		}
		defer d.WS().CloseNow()
		if d.Accept.Nonce == 0 || g.Nonce != strconv.FormatUint(d.Accept.Nonce, 10) {
			t.Fatalf("%s: inconsistent channel id", sub)
		}
		if d2, e := clientcore.DialData(ctx, ts.ep, g.Ticket, sub); e == nil {
			d2.WS().CloseNow()
			t.Fatal("ticket accepted twice")
		}
	}
	send("data.connect", term, true)
	check(proto.DataRefTerminal, proto.DataTerminalNemo)
	path := filepath.Join(t.TempDir(), "origin.txt")
	if err := os.WriteFile(path, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	ref := proto.NewID("download")
	send("block.method", o("session_id", cr.SessionID, "block_id", bid, "method", "download_begin", "args", o("ref", ref, "path", path)), true)
	check(ref, proto.DataBytes)
}
