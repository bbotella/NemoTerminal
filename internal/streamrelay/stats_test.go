// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package streamrelay

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// covers: FWD-PANEL-001
func TestMeasuredRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var sent, received atomic.Int64
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		stream, e := ln.Accept()
		if e != nil {
			return
		}
		defer stream.Close()
		_ = stream.SetDeadline(time.Now().Add(6 * time.Second))
		b, e := io.ReadAll(stream)
		if e == nil && string(b) == "sample" {
			_, _ = stream.Write([]byte("ack"))
		}
	}()
	done := make(chan Outcome, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer ws.CloseNow()
		nc, e := net.Dial("tcp", ln.Addr().String())
		if e != nil {
			return
		}
		done <- RelayMeasured(ctx, ws, nc, func(down, up int) { sent.Add(int64(up)); received.Add(int64(down)) })
	}))
	defer srv.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for _, s := range []string{"sa", "mple", ""} {
		if e := ws.Write(ctx, websocket.MessageBinary, []byte(s)); e != nil {
			t.Fatal(e)
		}
	}
	var got []byte
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 0 {
			break
		}
		got = append(got, data...)
	}
	select {
	case out := <-done:
		if out != Done || string(got) != "ack" || received.Load() != 3 || sent.Load() != 6 {
			t.Fatalf("%v: %q, up=%d down=%d", out, got, sent.Load(), received.Load())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
