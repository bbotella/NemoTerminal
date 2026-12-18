// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package streamrelay

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/coder/websocket"
)

// BenchmarkRelay pushes bytes from a TCP peer through a relay, over a
// WebSocket, to a reader, as a forward does.
func BenchmarkRelay(b *testing.B) {
	ctx := context.Background()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		nc, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return
		}
		Relay(ctx, ws, nc)
		ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()
	ws, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		b.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	peer, _ := ln.Accept()
	buf := make([]byte, 1<<20)
	b.SetBytes(int64(len(buf)))
	b.ResetTimer()
	go func() {
		for i := 0; i < b.N; i++ {
			peer.Write(buf)
		}
	}()
	want := int64(b.N) * int64(len(buf))
	for got := int64(0); got < want; {
		_, r, err := ws.Reader(ctx)
		if err != nil {
			b.Fatal(err)
		}
		n, _ := io.Copy(io.Discard, r)
		got += n
	}
	b.StopTimer()
	peer.Close()
	ws.CloseNow()
}

// BenchmarkRelayInbound pushes bytes from a WebSocket writer through a
// relay to a TCP peer.
func BenchmarkRelayInbound(b *testing.B) {
	ctx := context.Background()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(1 << 20)
		nc, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return
		}
		Relay(ctx, ws, nc)
		ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()
	ws, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		b.Fatal(err)
	}
	peer, _ := ln.Accept()
	msg := make([]byte, chunk)
	const total = 1 << 20
	b.SetBytes(total)
	b.ResetTimer()
	go func() {
		for i := 0; i < b.N*(total/chunk); i++ {
			if err := ws.Write(ctx, websocket.MessageBinary, msg); err != nil {
				return
			}
		}
	}()
	if _, err := io.CopyN(io.Discard, peer, int64(b.N)*total); err != nil {
		b.Fatal(err)
	}
	b.StopTimer()
	peer.Close()
	ws.CloseNow()
}

// benchForward joins two TCP peers through two relays, the server's (the
// accepting side) and the CLI's (the dialing side), over a WebSocket on a
// unix socket, as a forward does, and moves bytes one way.
func benchForward(b *testing.B, down, bigBuf bool) {
	ctx := context.Background()
	sock := filepath.Join(b.TempDir(), "s")
	ul, err := net.Listen("unix", sock)
	if err != nil {
		b.Fatal(err)
	}
	target, _ := net.Listen("tcp", "127.0.0.1:0")
	defer target.Close()
	if bigBuf {
		ul = bufListener{ul}
	}
	go http.Serve(ul, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		nc, err := net.Dial("tcp", target.Addr().String())
		if err != nil {
			return
		}
		Relay(ctx, ws, nc)
		ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer ul.Close()
	ws, _, err := websocket.Dial(ctx, "ws://x/", &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := net.Dial("unix", sock)
			if err == nil && bigBuf {
				setBufs(c)
			}
			return c, err
		},
	}}})
	if err != nil {
		b.Fatal(err)
	}
	local, _ := net.Listen("tcp", "127.0.0.1:0")
	defer local.Close()
	go func() {
		nc, err := local.Accept()
		if err != nil {
			return
		}
		Relay(ctx, ws, nc)
	}()
	app, _ := net.Dial("tcp", local.Addr().String())
	far, _ := target.Accept()
	src, dst := app, far
	if down {
		src, dst = far, app
	}
	buf := make([]byte, 1<<20)
	b.SetBytes(int64(len(buf)))
	b.ResetTimer()
	go func() {
		for i := 0; i < b.N; i++ {
			src.Write(buf)
		}
	}()
	if _, err := io.CopyN(io.Discard, dst, int64(b.N)*int64(len(buf))); err != nil {
		b.Fatal(err)
	}
	b.StopTimer()
	app.Close()
	far.Close()
}

func BenchmarkForwardUp(b *testing.B)      { benchForward(b, false, false) }
func BenchmarkForwardDown(b *testing.B)    { benchForward(b, true, false) }
func BenchmarkForwardUpBuf(b *testing.B)   { benchForward(b, false, true) }
func BenchmarkForwardDownBuf(b *testing.B) { benchForward(b, true, true) }

type bufListener struct{ net.Listener }

func (l bufListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		setBufs(c)
	}
	return c, err
}

func setBufs(c net.Conn) {
	u := c.(*net.UnixConn)
	u.SetReadBuffer(512 << 10)
	u.SetWriteBuffer(512 << 10)
}
