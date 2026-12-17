// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command sockproxy relays a Unix socket to another Unix socket and logs every
// byte in both directions. It is used to observe a reference server's wire
// protocol black-box (spec/validation.md §4). It never modifies traffic.
//
//	sockproxy -listen /tmp/t/proxy.sock -target /tmp/t/rex.sock -log /tmp/t/trace.log
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	listen := flag.String("listen", "", "Unix socket path to listen on")
	target := flag.String("target", "", "Unix socket path to forward to")
	logPath := flag.String("log", "", "trace file (default stderr)")
	flag.Parse()
	if *listen == "" || *target == "" {
		flag.Usage()
		os.Exit(2)
	}
	out := io.Writer(os.Stderr)
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		out = f
	}
	_ = os.Remove(*listen)
	ln, err := net.Listen("unix", *listen)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.Chmod(*listen, 0o600); err != nil {
		log.Fatal(err)
	}
	t := &tracer{w: out}
	var n atomic.Int64
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go relay(c, *target, n.Add(1), t)
	}
}

type tracer struct {
	mu sync.Mutex
	w  io.Writer
}

// record writes one chunk as a header line followed by a Go-quoted body, so
// binary frames and text stay readable and unambiguous.
func (t *tracer) record(conn int64, dir string, b []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintf(t.w, "%s conn=%d %s len=%d\n%s\n",
		time.Now().Format("15:04:05.000000"), conn, dir, len(b), strconv.Quote(string(b)))
}

func relay(client net.Conn, target string, id int64, t *tracer) {
	defer client.Close()
	server, err := net.Dial("unix", target)
	if err != nil {
		t.record(id, "dial-error", []byte(err.Error()))
		return
	}
	defer server.Close()
	t.record(id, "open", nil)
	var wg sync.WaitGroup
	wg.Add(2)
	go pipe(&wg, server, client, id, "c->s", t)
	go pipe(&wg, client, server, id, "s->c", t)
	wg.Wait()
	t.record(id, "close", nil)
}

func pipe(wg *sync.WaitGroup, dst, src net.Conn, id int64, dir string, t *tracer) {
	defer wg.Done()
	buf := make([]byte, 64*1024)
	ws := &wsDecoder{}
	for {
		n, err := src.Read(buf)
		if n > 0 {
			for _, m := range ws.feed(buf[:n]) {
				t.record(id, dir+" "+m.kind, m.data)
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	// Half-close so the peer sees EOF while the other direction drains.
	if uc, ok := dst.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
}
