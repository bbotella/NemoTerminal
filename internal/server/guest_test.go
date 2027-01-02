// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

const guestMethod = "server.pairing.admit"
const testAddress = "fixture://only-in-the-reply"

var testDevice = "nodekey:" + strings.Repeat("12", 32)

// Implement just the host side of the session fixture. No network service,
// external keys or pairing software is used. Tickets here are test counters.
type guestHost struct {
	ep                   clientcore.Endpoint
	session, block, host string
	admissions           chan proto.Message
	requests             chan proto.Message
	hold                 chan struct{}
	delayed              atomic.Bool
	invalid              atomic.Bool
	next                 atomic.Uint32
	tickets              sync.Map
}

func newGuestHost(t *testing.T) *guestHost {
	t.Helper()
	g := &guestHost{
		ep:      clientcore.Endpoint{Network: "unix", Address: filepath.Join(shortDir(t), "guest.sock")},
		session: proto.NewID("session"), block: proto.NewID("block"), host: proto.NewID("host"),
		admissions: make(chan proto.Message, 8), requests: make(chan proto.Message, 8), hold: make(chan struct{}),
	}
	ln, e := net.Listen("unix", g.ep.Address)
	if e != nil {
		t.Fatal(e)
	}
	srv := &http.Server{Handler: g}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return g
}

func (g *guestHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, e := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto.Subprotocol, proto.DataTerminalNemo, proto.DataBytes}})
	if e != nil {
		return
	}
	defer ws.CloseNow()
	ctx, done := context.WithTimeout(r.Context(), 20*time.Second)
	defer done()
	kind, hello, e := ws.Read(ctx)
	if e != nil {
		return
	}
	if r.URL.Path == proto.DataPath {
		if kind != websocket.MessageBinary || len(hello) != 1+proto.TicketBytes || hello[0] != proto.DataHello {
			return
		}
		if _, ok := g.tickets.LoadAndDelete(string(hello[1:])); !ok {
			_ = ws.Write(ctx, websocket.MessageBinary, []byte{proto.DataReject, proto.RejectTicket})
			return
		}
		_ = ws.Write(ctx, websocket.MessageBinary, proto.Accept{Lifetime: 12000, Nonce: 151}.Marshal())
		_ = ws.Write(ctx, websocket.MessageBinary, []byte("guest-test"))
		_, _, _ = ws.Read(ctx)
		return
	}
	if kind != websocket.MessageText {
		return
	}
	reply := func(v any) error { return ws.Write(ctx, websocket.MessageText, rawJSON(v)) }
	if reply(proto.Welcome{Type: "welcome", Client: proto.WelcomeClient{ID: proto.NewID("client")}, APIRevision: 77, APIServerRevision: 77}) != nil {
		return
	}
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var m proto.Message
		if json.Unmarshal(b, &m) != nil {
			return
		}
		a := proto.Message{ID: m.ID, Type: "response"}
		body := o()
		switch m.Method {
		case "server.status":
			body = o("instance_id", "guest-test", "host_id", g.host)
		case "session.create":
			body = o("session_id", g.session)
		case "session.new_block":
			body = o("block_id", g.block)
		case "session.describe_block":
			body = o("block", o("creator_name", TerminalCreator, "flavor", TerminalShellFlavor))
		case "session.list_blocks":
			body = o("blocks", []any{})
		case guestMethod:
			g.admissions <- m
			if g.delayed.Load() {
				select {
				case <-g.hold:
				case <-ctx.Done():
					return
				}
			}
			body = o("address", testAddress, "ignore", "discard-me")
		case "block.method":
			body = o("items", []obj{o("ref", "drag:host")})
		case "data.connect":
			g.requests <- m
			raw := bytes.Repeat([]byte{byte(g.next.Add(1))}, proto.TicketBytes)
			key := base64.RawURLEncoding.EncodeToString(raw)
			g.tickets.Store(string(raw), true)
			body = o("ticket", key, "expires_in_ms", 12000)
			if m.ForwardedFor != "" {
				var request struct {
					Ref string `json:"data_ref_id"`
					Sub string `json:"subprotocol"`
				}
				if json.Unmarshal(m.Payload, &request) != nil {
					return
				}
				grant := proto.IssuedTicket{Ticket: key, DataRefID: request.Ref, Subprotocol: request.Sub, ChannelNonce: "151", ExpiresInMS: 12000}
				if g.invalid.Load() {
					grant.DataRefID = "other"
				}
				a.IssuedTickets = []proto.IssuedTicket{grant}
			}
		}
		a.Payload = rawJSON(body)
		if reply(a) != nil {
			return
		}
	}
}

func remoteTestPane(t *testing.T, c *evConn, sid, endpoint string) string {
	t.Helper()
	host := registerPeer(t, c, endpoint)
	var r struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", sid, "flavor", TerminalShellFlavor, "host", host, "options", o("shell", "none", "command", []string{"/bin/cat"})), &r)
	if r.ID == "" {
		t.Fatal("missing proxy")
	}
	return r.ID
}

func guestTarget(sid, bid string) obj {
	return o("device_id", testDevice, "session_id", sid, "block_id", bid)
}

func guestRequest(sid, bid string) obj {
	return o("session_id", sid, "block_id", bid, "data_ref_id", proto.DataRefTerminal, "subprotocol", proto.DataTerminalNemo)
}

func guestFrame(t *testing.T, ch <-chan proto.Message) proto.Message {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("no forwarded request")
		return proto.Message{}
	}
}

// covers: DATA-GUEST-001
func TestGuestAdmission(t *testing.T) {
	far := startServer(t, nil)
	near := startServer(t, nil)
	c := dial(t, near)
	cr := c.createSession("guest", cmdBlock("/bin/cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	for _, test := range []struct {
		payload obj
		code    string
	}{
		{o(), "bad_request"},
		{o("device_id", testDevice), "bad_request"},
		{o("device_id", testDevice, "session_id", sid), "bad_request"},
		{o("device_id", testDevice, "block_id", bid), "bad_request"},
		{o("device_id", "invalid", "session_id", sid, "block_id", bid), "bad_request"},
		{guestTarget(sid, bid), "not_supported"},
		{guestTarget(sid, proto.NewID("block")), "not_found"},
	} {
		if e := c.callAny(guestMethod, test.payload); e == nil || e.Code != test.code {
			t.Fatalf("expected %s, got %v", test.code, e)
		}
	}
	id := remoteTestPane(t, c, sid, far.ep.String())
	if e := dial(t, near).callAny(guestMethod, guestTarget(sid, id)); !notAttached(e, sid) {
		t.Fatalf("attachment: %v", e)
	}
	if e := c.callAny(guestMethod, guestTarget(sid, id)); e == nil || e.Code != "not_supported" {
		t.Fatalf("nemo host: %v", e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stream, e := c.OpenTerminal(ctx, sid, id)
	if e != nil {
		t.Fatal(e)
	}
	defer stream.WS().CloseNow()
	if _, e := stream.Read(ctx); e != nil {
		t.Fatal(e)
	}
}

// covers: DATA-GUEST-001, DATA-GUEST-002
func TestGuestData(t *testing.T) {
	g := newGuestHost(t)
	near := startServer(t, func(cfg *Config) { cfg.Restore = true })
	c := dial(t, near)
	sid := c.createSession("guest", nil).SessionID
	bid := remoteTestPane(t, c, sid, g.ep.String())
	args := guestTarget(sid, bid)
	var result map[string]string
	c.call(guestMethod, args, &result)
	if len(result) != 1 || result["address"] != testAddress {
		t.Fatal("unexpected admission response")
	}
	sent := guestFrame(t, g.admissions)
	if sent.ForwardedFor != c.Welcome.Client.ID || len(readFields(sent.Payload)) != 1 || !bytes.Equal(readFields(sent.Payload)["device_id"], rawJSON(testDevice)) {
		t.Fatal("wrong client or forwarded arguments")
	}
	near.srv.saveSnapshot()
	var saved bool
	err := filepath.WalkDir(near.srv.cfg.StateDir, func(path string, d os.DirEntry, e error) error {
		if e != nil || !d.Type().IsRegular() {
			return e
		}
		b, e := os.ReadFile(path)
		saved = saved || bytes.Contains(b, []byte(g.block))
		if bytes.Contains(b, []byte(testAddress)) || bytes.Contains(b, []byte(testDevice)) {
			t.Error("transient guest details persisted")
		}
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	if !saved {
		t.Fatal("the test must inspect a saved remote block")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ticket := func(cli *evConn) string {
		t.Helper()
		var reply struct {
			Ticket string
			Exp    int64 `json:"expires_in_ms"`
		}
		cli.call("data.connect", guestRequest(sid, bid), &reply)
		if reply.Ticket == "" || reply.Exp <= 0 {
			t.Fatal("missing ticket")
		}
		return reply.Ticket
	}
	open := func(ep clientcore.Endpoint, k string, success bool) {
		t.Helper()
		d, e := clientcore.DialData(ctx, ep, k, proto.DataTerminalNemo)
		if e != nil {
			if success {
				t.Fatal(e)
			}
			return
		}
		defer d.WS().CloseNow()
		if !success {
			t.Fatal("unexpected grant")
		}
		p, e := d.ReadRaw(ctx)
		if e != nil || string(p) != "guest-test" || d.Accept.Nonce != 151 {
			t.Fatal("wrong stream")
		}
	}
	for _, ep := range []clientcore.Endpoint{g.ep, near.ep} {
		k := ticket(c)
		m := guestFrame(t, g.requests)
		f := readFields(m.Payload)
		if m.ForwardedFor != c.Welcome.Client.ID || !bytes.Equal(f["session_id"], rawJSON(g.session)) || !bytes.Equal(f["block_id"], rawJSON(g.block)) {
			t.Fatal("wrong stream scope")
		}
		open(ep, k, true)
		open(near.ep, k, false)
		open(g.ep, k, false)
	}
	// A repeated admission must leave an outstanding ticket usable.
	pending := ticket(c)
	_ = guestFrame(t, g.requests)
	c.call(guestMethod, args, nil)
	_ = guestFrame(t, g.admissions)
	open(near.ep, pending, true)
	other := dial(t, near)
	other.attach(sid)
	ordinary := func(cli *evConn) {
		t.Helper()
		k := ticket(cli)
		open(g.ep, k, false)
		open(near.ep, k, true)
		if guestFrame(t, g.requests).ForwardedFor != "" {
			t.Fatal("delegation crossed client, policy or attachment")
		}
	}
	ordinary(other)
	g.invalid.Store(true)
	if e := c.callAny("data.connect", guestRequest(sid, bid)); e == nil || e.Code != "block_unavailable" {
		t.Fatalf("bad stream grant: %v", e)
	}
	_ = guestFrame(t, g.requests)
	g.invalid.Store(false)
	k := ticket(c)
	_ = guestFrame(t, g.requests)
	pol := devicepolicy.Unmanaged()
	pol.Pairing.Allowed = false
	near.srv.applyDevicePolicy(pol)
	open(near.ep, k, false)
	if e := c.callAny(guestMethod, args); e == nil || e.Code != "blocked_by_device_policy" {
		t.Fatalf("policy: %v", e)
	}
	near.srv.applyDevicePolicy(devicepolicy.Unmanaged())
	ordinary(c)
	c.call(guestMethod, args, nil)
	_ = guestFrame(t, g.admissions)
	c.call("session.detach", o("session_id", sid), nil)
	c.attach(sid)
	ordinary(c)
}

// covers: DATA-GUEST-001
func TestGuestAdmissionPending(t *testing.T) {
	g := newGuestHost(t)
	g.delayed.Store(true)
	near := startServer(t, nil)
	c := dial(t, near)
	sid := c.createSession("guest", nil).SessionID
	bid := remoteTestPane(t, c, sid, g.ep.String())
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	reply := make(chan error, 1)
	go func() { reply <- c.Call(ctx, guestMethod, guestTarget(sid, bid), nil) }()
	_ = guestFrame(t, g.admissions)
	// A slow host cannot hold up an unrelated request on this connection.
	if err := c.Call(ctx, "session.detach", o("session_id", sid), nil); err != nil {
		close(g.hold)
		t.Fatal(err)
	}
	c.attach(sid)
	close(g.hold)
	if e, ok := (<-reply).(*proto.Error); !ok || e.Code != "block_unavailable" {
		t.Fatalf("expired request: %v", e)
	}
}

// covers: DATA-GUEST-002 TREE-HOSTFILES-001
func TestGuestFileDrop(t *testing.T) {
	for _, noFS := range []bool{false, true} {
		g := newGuestHost(t)
		near := startServer(t, func(cfg *Config) { cfg.NoFS = noFS })
		c := dial(t, near)
		sid := c.createSession("guest", nil).SessionID
		bid := remoteTestPane(t, c, sid, g.ep.String())
		c.call(guestMethod, guestTarget(sid, bid), nil)
		args := o("session_id", sid, "block_id", bid, "method", "drag", "args", o("at", o("x", 1, "y", 1)))
		if noFS {
			if e := c.callAny("block.method", args); e == nil || e.Code != "refused" {
				t.Fatalf("file policy: %v", e)
			}
			continue
		}
		for _, ep := range []clientcore.Endpoint{g.ep, near.ep} {
			var drag struct{ Items []struct{ Ref string } }
			c.call("block.method", args, &drag)
			if len(drag.Items) != 1 || drag.Items[0].Ref == "" || drag.Items[0].Ref == "drag:host" {
				t.Fatal("expected a local item reference")
			}
			var result struct{ Ticket string }
			c.call("data.connect", o("session_id", sid, "block_id", bid, "data_ref_id", drag.Items[0].Ref, "subprotocol", proto.DataBytes), &result)
			m := guestFrame(t, g.requests)
			if m.ForwardedFor != c.Welcome.Client.ID || !bytes.Equal(readFields(m.Payload)["data_ref_id"], rawJSON("drag:host")) {
				t.Fatal("wrong client or item reference")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			d, e := clientcore.DialData(ctx, ep, result.Ticket, proto.DataBytes)
			if e != nil {
				cancel()
				t.Fatal(e)
			}
			data, e := d.ReadRaw(ctx)
			d.WS().CloseNow()
			cancel()
			if e != nil || string(data) != "guest-test" {
				t.Fatalf("file bytes: %v", e)
			}
		}
	}
}

// covers: DATA-GUEST-001 DATA-GUEST-002
func TestGuestReplyChecks(t *testing.T) {
	for _, code := range []string{"method_not_found", "timeout", "conflict", "refused", "unknown"} {
		if err := guestFailure(proto.Errorf(code, testAddress)); strings.Contains(err.Error(), testAddress) {
			t.Error("private address in error")
		}
	}
	k := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{123}, proto.TicketBytes))
	grant := proto.IssuedTicket{Ticket: k, DataRefID: "term", Subprotocol: "test", ChannelNonce: "151", ExpiresInMS: 12000}
	body := rawJSON(o("ticket", k, "expires_in_ms", 12000))
	for _, modify := range []func(*proto.IssuedTicket){
		func(g *proto.IssuedTicket) { g.ChannelNonce = "unavailable" },
		func(g *proto.IssuedTicket) { g.Subprotocol = "different" },
		func(g *proto.IssuedTicket) { g.ExpiresInMS = 11999 },
		func(g *proto.IssuedTicket) { g.Ticket = "" },
	} {
		bad := grant
		modify(&bad)
		if _, _, e := checkGuestGrant(body, []proto.IssuedTicket{bad}, "term", "test"); e == nil {
			t.Error("inconsistent grant")
		}
	}
}
