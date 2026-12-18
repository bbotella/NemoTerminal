// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rogpeppe/go-internal/testscript"
)

// A data connection is a block's data stream (spec/protocols/data-stream.md)
// opened with a ticket that a ctl connection asks for:
//
//	data open NAME CTL SESSION BLOCK SUBPROTOCOL [REF]  stdout = accept, or reject 0xNN and the close
//	data read NAME DURATION                       stdout = what arrived within DURATION, one item per line
//	data send NAME TEXT                           send TEXT as a binary message
//	data eof NAME                                 send an empty binary message
//	data close NAME                               close with code 1000
//
// REF is the data_ref_id (default terminal). For rex.data.bytes.v1, data
// read prints the bytes as `output "…"` and an empty message as `eof`.
//
// For rex.data.terminal.v1, data read prints `snapshot GHOSTSNP vN` for the
// first message, `output "…"` for the bytes that follow (consecutive
// messages joined, since servers cut them differently), `event {…}` for
// each in-band message, whose nonce must be the ACCEPT's, and
// `close CODE "reason"` when the server closes.
type dataConn struct {
	ws    *websocket.Conn
	nonce uint64
	first bool
	bytes bool // rex.data.bytes.v1: an empty message ends the stream

	mu   sync.Mutex
	msgs [][]byte
	end  error
	done chan struct{}
}

var dataConns = struct {
	sync.Mutex
	m map[string]*dataConn // work dir + name
}{m: map[string]*dataConn{}}

func dataCmd(cs *ctlSet) func(ts *testscript.TestScript, neg bool, args []string) {
	return func(ts *testscript.TestScript, neg bool, args []string) {
		if len(args) < 2 {
			ts.Fatalf("usage: data open|read|send|close NAME ...")
		}
		key := ts.Getenv("WORK") + "\x00" + args[1]
		get := func() *dataConn {
			dataConns.Lock()
			defer dataConns.Unlock()
			d := dataConns.m[key]
			if d == nil {
				ts.Fatalf("no data connection %q", args[1])
			}
			return d
		}
		switch args[0] {
		case "open":
			if len(args) != 6 && len(args) != 7 {
				ts.Fatalf("usage: data open NAME CTL SESSION BLOCK SUBPROTOCOL [REF]")
			}
			ref := "terminal"
			if len(args) == 7 {
				ref = args[6]
			}
			writeStdout(ts, dataOpen(ts, cs, key, args[2], args[3], args[4], args[5], ref))
		case "read":
			if len(args) != 3 {
				ts.Fatalf("usage: data read NAME DURATION")
			}
			wait, err := time.ParseDuration(args[2])
			ts.Check(err)
			d := get()
			select {
			case <-d.done:
			case <-time.After(wait):
			}
			writeStdout(ts, d.drain())
		case "send":
			if len(args) != 3 {
				ts.Fatalf("usage: data send NAME TEXT")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ts.Check(get().ws.Write(ctx, websocket.MessageBinary, []byte(args[2])))
		case "eof":
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ts.Check(get().ws.Write(ctx, websocket.MessageBinary, nil))
		case "close":
			_ = get().ws.Close(websocket.StatusNormalClosure, "")
		default:
			ts.Fatalf("data: unknown operation %q", args[0])
		}
	}
}

func dataOpen(ts *testscript.TestScript, cs *ctlSet, key, ctl, sid, bid, sub, ref string) string {
	c := cs.get(ts, ctl)
	c.n++
	id := "ctl-" + strconv.Itoa(c.n)
	payload, _ := json.Marshal(map[string]string{"session_id": sid, "block_id": bid, "data_ref_id": ref, "subprotocol": sub})
	msg := `{"type":"request","id":"` + id + `","method":"data.connect","payload":` + string(payload) + `}`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ts.Check(c.ws.Write(ctx, websocket.MessageText, []byte(msg)))
	var resp []byte
	select {
	case resp = <-c.resps:
	case <-ctx.Done():
		ts.Fatalf("data.connect: no response")
	}
	var m struct {
		Payload struct {
			Ticket string `json:"ticket"`
		} `json:"payload"`
		Error json.RawMessage `json:"error"`
	}
	ts.Check(json.Unmarshal(resp, &m))
	if m.Error != nil {
		ts.Fatalf("data.connect: %s", m.Error)
	}
	raw, err := base64.RawURLEncoding.DecodeString(m.Payload.Ticket)
	ts.Check(err)
	sock := ts.Getenv("NEMO_TEST_SOCK")
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}
	ws, _, err := websocket.Dial(ctx, "ws://rex/api/data", &websocket.DialOptions{HTTPClient: hc, Subprotocols: []string{sub}})
	ts.Check(err)
	ws.SetReadLimit(256 << 20)
	ts.Check(ws.Write(ctx, websocket.MessageBinary, append([]byte{0x01}, raw...)))
	_, first, err := ws.Read(ctx)
	if err != nil {
		ts.Fatalf("data: no answer to HELLO: %v", err)
	}
	if len(first) == 2 && first[0] == 0x82 {
		_, _, err := ws.Read(ctx)
		return fmt.Sprintf("reject 0x%02x %s\n", first[1], closeText(err))
	}
	if len(first) != 32 || first[0] != 0x81 {
		ts.Fatalf("data: answer to HELLO is %q", first)
	}
	d := &dataConn{ws: ws, nonce: binary.LittleEndian.Uint64(first[24:32]), first: sub == "rex.data.terminal.v1", bytes: sub == "rex.data.bytes.v1", done: make(chan struct{})}
	dataConns.Lock()
	dataConns.m[key] = d
	dataConns.Unlock()
	ts.Defer(func() { ws.CloseNow() })
	go func() {
		defer close(d.done)
		for {
			_, b, err := ws.Read(context.Background())
			d.mu.Lock()
			if err != nil {
				d.end = err
				d.mu.Unlock()
				return
			}
			d.msgs = append(d.msgs, b)
			d.mu.Unlock()
		}
	}()
	return "accept\n"
}

func closeText(err error) string {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return fmt.Sprintf("close %d %q", int(ce.Code), ce.Reason)
	}
	if err == nil {
		return "open"
	}
	return "close none"
}

var reRexEvent = regexp.MustCompile(`^\x1b_rex1;(\d+);(.*)\x1b\\$`)

// drain prints what has arrived since the last drain.
func (d *dataConn) drain() string {
	d.mu.Lock()
	msgs, end := d.msgs, d.end
	d.msgs, d.end = nil, nil
	d.mu.Unlock()
	var out strings.Builder
	var pending []byte
	flush := func() {
		if len(pending) > 0 {
			fmt.Fprintf(&out, "output %s\n", strconv.Quote(string(pending)))
			pending = nil
		}
	}
	for _, m := range msgs {
		if d.first {
			d.first = false
			if bytes.HasPrefix(m, []byte("GHOSTSNP")) && len(m) >= 10 {
				fmt.Fprintf(&out, "snapshot GHOSTSNP v%d\n", binary.LittleEndian.Uint16(m[8:10]))
			} else {
				fmt.Fprintf(&out, "first message is not a snapshot: %q\n", m[:min(len(m), 16)])
			}
			continue
		}
		if d.bytes && len(m) == 0 {
			flush()
			out.WriteString("eof\n")
			continue
		}
		if ev := reRexEvent.FindSubmatch(m); ev != nil {
			flush()
			if string(ev[1]) != strconv.FormatUint(d.nonce, 10) {
				fmt.Fprintf(&out, "event with a nonce other than the ACCEPT's: %s\n", ev[1])
			}
			fmt.Fprintf(&out, "event %s\n", ev[2])
			continue
		}
		pending = append(pending, m...)
	}
	flush()
	if end != nil {
		fmt.Fprintf(&out, "%s\n", closeText(end))
	}
	return out.String()
}
