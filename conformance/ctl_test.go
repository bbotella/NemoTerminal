// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rogpeppe/go-internal/testscript"
)

// A ctl connection is a raw control connection that a scenario opens,
// calls through, drops or closes, for behaviour no CLI command shows, such
// as a client taking itself back after its connection broke
// (SRV-CLIENT-005). Each scenario has its own set, keyed by name:
//
//	ctl open NAME [CLIENT]          hello (CLIENT is the hello's client object), stdout = welcome; sets $NAME_ID
//	ctl resume NAME FROM [CLIENT]   the same, with the reconnect token FROM was last given
//	ctl call NAME METHOD [PAYLOAD]  stdout = the response; with ! the call must fail or the connection be gone
//	ctl events NAME TYPE...         stdout = the events received so far of those (inner) types, one per line,
//	                                without "principal"; the others are dropped
//	ctl drop NAME                   cut the socket without a close frame
//	ctl close NAME                  close with code 1000
//
// JSON on stdout is indented, so that the normaliser sees it as it sees the
// CLI's.
type ctlConn struct {
	ws    *websocket.Conn
	raw   net.Conn
	token string
	n     int

	mu     sync.Mutex
	events [][]byte
	resps  chan []byte
	done   chan struct{}
}

type ctlSet struct {
	mu    sync.Mutex
	conns map[string]map[string]*ctlConn // work dir → name → connection
}

func newCtlSet() *ctlSet { return &ctlSet{conns: map[string]map[string]*ctlConn{}} }

func (cs *ctlSet) get(ts *testscript.TestScript, name string) *ctlConn {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c := cs.conns[ts.Getenv("WORK")][name]
	if c == nil {
		ts.Fatalf("ctl: no connection %q", name)
	}
	return c
}

func (cs *ctlSet) put(ts *testscript.TestScript, name string, c *ctlConn) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	w := ts.Getenv("WORK")
	if cs.conns[w] == nil {
		cs.conns[w] = map[string]*ctlConn{}
	}
	cs.conns[w][name] = c
}

func (cs *ctlSet) closeAll(work string) {
	cs.mu.Lock()
	m := cs.conns[work]
	delete(cs.conns, work)
	cs.mu.Unlock()
	for _, c := range m {
		c.ws.CloseNow()
	}
}

const ctlClient = `{"kind":"cli","platform":"test","name":"ctl","version":"0"}`

func (cs *ctlSet) cmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) < 2 {
		ts.Fatalf("usage: ctl open|resume|call|try|events|drop|close NAME ...")
	}
	op, name := args[0], args[1]
	switch op {
	case "open", "resume":
		client := ctlClient
		token := ""
		rest := args[2:]
		if op == "resume" {
			if len(rest) < 1 {
				ts.Fatalf("usage: ctl resume NAME FROM [CLIENT]")
			}
			token = cs.get(ts, rest[0]).token
			rest = rest[1:]
		}
		if len(rest) > 0 {
			client = rest[0]
		}
		hello := `{"type":"hello",`
		if token != "" {
			t, _ := json.Marshal(token)
			hello += `"reconnect_token":` + string(t) + `,`
		}
		hello += `"client":` + client + `,"api_revision":31}`
		c, welcome := ctlDial(ts, ts.Getenv("NEMO_TEST_SOCK"), hello)
		var w struct {
			Client struct {
				ID    string `json:"id"`
				Token string `json:"reconnect_token"`
			} `json:"client"`
		}
		ts.Check(json.Unmarshal(welcome, &w))
		c.token = w.Client.Token
		cs.put(ts, name, c)
		ts.Setenv(name+"_ID", w.Client.ID)
		writeStdout(ts, indent(welcome))
	case "send":
		// send writes a request without waiting; recv reads its answer.
		if len(args) < 3 {
			ts.Fatalf("usage: ctl send NAME METHOD [PAYLOAD]")
		}
		c := cs.get(ts, name)
		payload := "{}"
		if len(args) > 3 {
			payload = args[3]
		}
		c.n++
		msg := `{"type":"request","id":"ctl-` + strconv.Itoa(c.n) + `","method":` + quote(args[2]) + `,"payload":` + payload + `}`
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ts.Check(c.ws.Write(ctx, websocket.MessageText, []byte(msg)))
	case "recv":
		c := cs.get(ts, name)
		select {
		case resp := <-c.resps:
			var m struct {
				Payload json.RawMessage `json:"payload"`
				Error   json.RawMessage `json:"error"`
			}
			ts.Check(json.Unmarshal(resp, &m))
			if m.Error != nil {
				writeStdout(ts, indent(m.Error))
				if !neg {
					ts.Fatalf("ctl recv: the request failed: %s", m.Error)
				}
				return
			}
			if neg {
				ts.Fatalf("ctl recv: unexpected success")
			}
			writeStdout(ts, indent(m.Payload))
		case <-time.After(40 * time.Second):
			ts.Fatalf("ctl recv: no response")
		}
	case "wait":
		// wait NAME TYPE [FIELD] waits for an event of TYPE, takes it out
		// of the queue and prints it, or only FIELD of its payload. TYPE
		// block_event:NAME is a block event called NAME.
		if len(args) < 3 {
			ts.Fatalf("usage: ctl wait NAME TYPE [FIELD]")
		}
		c := cs.get(ts, name)
		deadline := time.Now().Add(10 * time.Second)
		for {
			c.mu.Lock()
			var found []byte
			for i, e := range c.events {
				if eventMatches(e, args[2]) {
					found = e
					c.events = append(c.events[:i:i], c.events[i+1:]...)
					break
				}
			}
			c.mu.Unlock()
			if found != nil {
				if len(args) > 3 {
					var ev struct {
						Payload map[string]json.RawMessage `json:"payload"`
					}
					ts.Check(json.Unmarshal(found, &ev))
					var str string
					if json.Unmarshal(ev.Payload[args[3]], &str) == nil {
						writeStdout(ts, str+"\n")
					} else {
						writeStdout(ts, string(ev.Payload[args[3]])+"\n")
					}
					return
				}
				writeStdout(ts, string(rePrincipal.ReplaceAll(found, nil))+"\n")
				return
			}
			if time.Now().After(deadline) {
				if neg {
					return
				}
				ts.Fatalf("ctl wait: no %s event", args[2])
			}
			time.Sleep(20 * time.Millisecond)
		}
	case "call", "try":
		// try is call that accepts either outcome, for probes.
		if len(args) < 3 {
			ts.Fatalf("usage: ctl call|try NAME METHOD [PAYLOAD]")
		}
		try := op == "try"
		c := cs.get(ts, name)
		payload := "{}"
		if len(args) > 3 {
			payload = args[3]
		}
		c.n++
		id := "ctl-" + strconv.Itoa(c.n)
		msg := `{"type":"request","id":"` + id + `","method":` + quote(args[2]) + `,"payload":` + payload + `}`
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := c.ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			if neg {
				writeStdout(ts, "")
				return
			}
			ts.Fatalf("ctl call %s: %v", args[2], err)
		}
		var resp []byte
		select {
		case resp = <-c.resps:
		case <-c.done:
		case <-ctx.Done():
		}
		if resp == nil {
			if neg {
				writeStdout(ts, "")
				return
			}
			ts.Fatalf("ctl call %s: no response", args[2])
		}
		var m struct {
			Payload json.RawMessage `json:"payload"`
			Error   json.RawMessage `json:"error"`
		}
		ts.Check(json.Unmarshal(resp, &m))
		if m.Error != nil {
			writeStdout(ts, indent(m.Error))
			if !neg && !try {
				ts.Fatalf("ctl call %s failed: %s", args[2], m.Error)
			}
			return
		}
		if neg && !try {
			ts.Fatalf("ctl call %s: unexpected success", args[2])
		}
		writeStdout(ts, indent(m.Payload))
	case "events":
		c := cs.get(ts, name)
		c.mu.Lock()
		evs := c.events
		c.events = nil
		c.mu.Unlock()
		var out strings.Builder
		for _, e := range evs {
			if typ := eventType(e); slices.Contains(args[2:], typ) {
				out.Write(rePrincipal.ReplaceAll(e, nil))
				out.WriteByte('\n')
			}
		}
		writeStdout(ts, out.String())
	case "drop":
		_ = cs.get(ts, name).raw.Close()
	case "close":
		_ = cs.get(ts, name).ws.Close(websocket.StatusNormalClosure, "")
	default:
		ts.Fatalf("ctl: unknown operation %q", op)
	}
}

var rePrincipal = regexp.MustCompile(`,"principal":\{[^}]*\}`)

// eventType is an event's inner type for session events, else its type.
// eventMatches reports whether e is of type typ, or, for
// block_event:NAME, a block event called NAME.
func eventMatches(e []byte, typ string) bool {
	t, name, ok := strings.Cut(typ, ":")
	if eventType(e) != t {
		return false
	}
	if !ok {
		return true
	}
	var ev struct {
		Payload struct {
			Event struct {
				Payload struct {
					Name string `json:"name"`
				} `json:"payload"`
			} `json:"event"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(e, &ev)
	return ev.Payload.Event.Payload.Name == name
}

func eventType(e []byte) string {
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(e, &ev)
	if ev.Type == "session_event" {
		return ev.Payload.Event.Type
	}
	return ev.Type
}

func ctlDial(ts *testscript.TestScript, sock, hello string) (*ctlConn, []byte) {
	c := &ctlConn{resps: make(chan []byte, 16), done: make(chan struct{})}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		nc, err := d.DialContext(ctx, "unix", sock)
		c.raw = nc
		return nc, err
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "http://rex/api/control", &websocket.DialOptions{HTTPClient: hc, Subprotocols: []string{"rex.control.v1"}})
	ts.Check(err)
	ws.SetReadLimit(16 << 20)
	c.ws = ws
	ts.Check(ws.Write(ctx, websocket.MessageText, []byte(hello)))
	_, welcome, err := ws.Read(ctx)
	ts.Check(err)
	go func() {
		defer close(c.done)
		for {
			_, b, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			var m struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			switch m.Type {
			case "event":
				c.mu.Lock()
				c.events = append(c.events, m.Payload)
				c.mu.Unlock()
			case "response":
				c.resps <- b
			}
		}
	}()
	return c, welcome
}

func indent(b []byte) string {
	var out bytes.Buffer
	if json.Indent(&out, b, "", "  ") != nil {
		return string(b) + "\n"
	}
	return out.String() + "\n"
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// writeStdout writes the command's stdout.
func writeStdout(ts *testscript.TestScript, s string) {
	_, err := ts.Stdout().Write([]byte(s))
	ts.Check(err)
}
