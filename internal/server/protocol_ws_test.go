// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// unixHTTPClient sends HTTP requests over the server's socket.
func unixHTTPClient(ep clientcore.Endpoint) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", ep.Address)
		},
	}}
}

// dialOpts opens a WebSocket on the server's socket with the given URL and
// options.
func dialOpts(t *testing.T, ep clientcore.Endpoint, url string, opts websocket.DialOptions) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	opts.HTTPClient = unixHTTPClient(ep)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, url, &opts)
	if ws != nil {
		ws.SetReadLimit(8 << 20)
		t.Cleanup(func() { ws.CloseNow() })
	}
	return ws, resp, err
}

const testHello = `{"type":"hello","client":{"kind":"cli","platform":"test","name":"ws","version":"0"}}`

// helloWelcome sends hello and returns the welcome.
func helloWelcome(t *testing.T, ws *websocket.Conn) proto.Welcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(testHello)); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("reading welcome: %v", err)
	}
	var w proto.Welcome
	if err := json.Unmarshal(data, &w); err != nil || w.Type != "welcome" {
		t.Fatalf("welcome = %q (%v)", data, err)
	}
	return w
}

// roundTrip sends one request and returns the response.
func roundTrip(t *testing.T, ws *websocket.Conn, id, method string) proto.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, _ := json.Marshal(proto.Message{Type: "request", ID: id, Method: method})
	if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		var m proto.Message
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("bad message %q", data)
		}
		if m.Type == "response" && m.ID == id {
			return m
		}
	}
}

// covers: PROTO-WS-001
func TestControlUpgradeAndSubprotocol(t *testing.T) {
	ts := startServer(t, nil)

	// GET /api/control upgrade offering rex.control.v1 selects it.
	ws, resp, err := dialOpts(t, ts.ep, "ws://rex"+proto.ControlPath, websocket.DialOptions{Subprotocols: []string{"other.v9", proto.Subprotocol}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.ProtoMajor != 1 || resp.ProtoMinor != 1 {
		t.Errorf("upgrade reply = %s %s, want HTTP/1.1 101", resp.Proto, resp.Status)
	}
	if got := ws.Subprotocol(); got != proto.Subprotocol {
		t.Fatalf("selected subprotocol %q, want %q", got, proto.Subprotocol)
	}
	helloWelcome(t, ws)

	// An upgrade offering no supported subprotocol, or none at all, is
	// refused: the dial fails or the server closes before any welcome.
	for name, subs := range map[string][]string{"unsupported": {"foo.v1"}, "none": nil} {
		t.Run(name, func(t *testing.T) {
			ws, _, err := dialOpts(t, ts.ep, "ws://rex"+proto.ControlPath, websocket.DialOptions{Subprotocols: subs})
			if err != nil {
				return // refused at the upgrade
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = ws.Write(ctx, websocket.MessageText, []byte(testHello))
			_, data, err := ws.Read(ctx)
			if err == nil {
				t.Fatalf("upgrade with subprotocols %v was served: got %q", subs, data)
			}
			if ctx.Err() != nil {
				t.Fatalf("upgrade with subprotocols %v was left open", subs)
			}
		})
	}

	// A plain GET without the upgrade is not a control connection.
	hc := unixHTTPClient(ts.ep)
	r, err := hc.Get("http://rex" + proto.ControlPath)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode == http.StatusSwitchingProtocols || r.StatusCode < 400 {
		t.Errorf("GET without upgrade = %s, want a 4xx refusal", r.Status)
	}
}

// covers: PROTO-WS-002
func TestControlAnyHost(t *testing.T) {
	ts := startServer(t, nil)
	for _, host := range []string{"rex", "localhost", "127.0.0.1:9", "example.invalid", "x.y.z:65535"} {
		t.Run(host, func(t *testing.T) {
			ws, _, err := dialOpts(t, ts.ep, "ws://"+host+proto.ControlPath, websocket.DialOptions{
				Subprotocols: []string{proto.Subprotocol},
				HTTPHeader:   http.Header{"Origin": {"http://elsewhere.invalid"}},
			})
			if err != nil {
				t.Fatalf("Host %q: %v", host, err)
			}
			helloWelcome(t, ws)
			if m := roundTrip(t, ws, "h1", "server.version"); m.Error != nil {
				t.Fatalf("Host %q: %+v", host, m.Error)
			}
		})
	}
}

// covers: PROTO-WS-003
func TestControlCompression(t *testing.T) {
	ts := startServer(t, nil)
	modes := map[string]websocket.CompressionMode{
		"no-context-takeover": websocket.CompressionNoContextTakeover,
		"disabled":            websocket.CompressionDisabled,
	}
	for name, mode := range modes {
		t.Run(name, func(t *testing.T) {
			ws, resp, err := dialOpts(t, ts.ep, "ws://rex"+proto.ControlPath, websocket.DialOptions{
				Subprotocols: []string{proto.Subprotocol}, CompressionMode: mode,
			})
			if err != nil {
				t.Fatal(err)
			}
			ext := strings.ToLower(resp.Header.Get("Sec-WebSocket-Extensions"))
			if mode == websocket.CompressionNoContextTakeover {
				for _, want := range []string{"permessage-deflate", "client_no_context_takeover", "server_no_context_takeover"} {
					if !strings.Contains(ext, want) {
						t.Errorf("Sec-WebSocket-Extensions = %q, lacks %s", ext, want)
					}
				}
			} else if ext != "" {
				t.Errorf("extension %q negotiated although the client offered none", ext)
			}
			helloWelcome(t, ws)
			// A large reply (the API description) arrives whole, compressed
			// or not; so do small ones.
			m := roundTrip(t, ws, "big", "help.all")
			if m.Error != nil || len(m.Payload) < 1024 {
				t.Fatalf("help.all: error %+v, %d bytes", m.Error, len(m.Payload))
			}
			var v any
			if err := json.Unmarshal(m.Payload, &v); err != nil {
				t.Fatalf("help.all payload: %v", err)
			}
			if m := roundTrip(t, ws, "small", "server.version"); m.Error != nil {
				t.Fatalf("server.version: %+v", m.Error)
			}
		})
	}
}

// covers: PROTO-WS-004
func TestControlFraming(t *testing.T) {
	ts := startServer(t, nil)
	ws, _, err := dialOpts(t, ts.ep, "ws://rex"+proto.ControlPath, websocket.DialOptions{Subprotocols: []string{proto.Subprotocol}})
	if err != nil {
		t.Fatal(err)
	}
	helloWelcome(t, ws)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// One text message split into several frames is one request.
	w, err := ws.Writer(ctx, websocket.MessageText)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`{"type":"request",`, `"id":"split-1",`, `"method":"server.version"}`} {
		if _, err := io.WriteString(w, part); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m proto.Message
	if err := json.Unmarshal(data, &m); err != nil || m.Type != "response" || m.ID != "split-1" || m.Error != nil {
		t.Fatalf("reply to a fragmented request = %q", data)
	}

	// A binary message closes the connection with 1003.
	if err := ws.Write(ctx, websocket.MessageBinary, []byte(`{"type":"request","id":"b","method":"server.version"}`)); err != nil {
		t.Fatal(err)
	}
	_, data, err = ws.Read(ctx)
	if got := websocket.CloseStatus(err); got != websocket.StatusUnsupportedData {
		t.Fatalf("after a binary message: %q, %v (status %d), want close 1003", data, err, got)
	}
}

// covers: PROTO-WS-005
func TestOtherHTTPPaths(t *testing.T) {
	ts := startServer(t, nil)
	hc := unixHTTPClient(ts.ep)

	// GET /api/help serves the API description.
	r, err := hc.Get("http://rex" + proto.HelpPath)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	var v any
	if r.StatusCode != http.StatusOK || json.Unmarshal(body, &v) != nil {
		t.Errorf("GET %s = %s, %d bytes; want 200 with JSON", proto.HelpPath, r.Status, len(body))
	}

	// GET /api/data is routed to the data stream: the upgrade succeeds and
	// a bogus ticket gets a data-stream REJECT, not an HTTP error.
	ws, _, err := dialOpts(t, ts.ep, "ws://rex"+proto.DataPath, websocket.DialOptions{Subprotocols: []string{proto.DataTerminalNemo}})
	if err != nil {
		t.Fatalf("GET %s upgrade: %v", proto.DataPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hello := append([]byte{proto.DataHello}, make([]byte, proto.TicketBytes)...)
	if err := ws.Write(ctx, websocket.MessageBinary, hello); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil || len(data) < 2 || data[0] != proto.DataReject || data[1] != proto.RejectTicket {
		t.Fatalf("data stream with a bogus ticket: %x, %v; want REJECT 0x01", data, err)
	}

	// /llms.txt and /llms.html are a SHOULD: report, do not fail.
	for _, p := range []string{"/llms.txt", "/llms.html"} {
		r, err := hc.Get("http://rex" + p)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Logf("GET %s = %s (SHOULD be served with an API overview)", p, r.Status)
		}
	}
}
