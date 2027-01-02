// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

// tcp drives plain sockets for the forwarding scenarios. An ADDR with a
// slash in it is a Unix socket's path.
//
//	tcp echo NAME [PATH]     listen on 127.0.0.1 (or PATH) and answer each read with "echo:" and the bytes;
//	                         sets NAME_PORT, or nothing for PATH
//	tcp quiet NAME PATH    accept and drain, without answering any read
//	tcp free NAME            sets NAME_PORT to a port nothing listens on
//	tcp dial NAME ADDR       connect
//	tcp send NAME TEXT       write TEXT
//	tcp shut NAME            end this side's writes
//	tcp read NAME DURATION   stdout = what arrived within DURATION as `data "…"`, then `eof`
//	                         or `reset` if the connection ended
//	tcp close NAME           close
//	tcp ends ADDR DURATION   stdout = `ended` if a connection to ADDR is refused, reset or ended
//	                         within DURATION, else `open`
type tcpConn struct {
	nc   net.Conn
	mu   sync.Mutex
	data []byte
	end  error
	done chan struct{}
}

var tcpConns = struct {
	sync.Mutex
	m map[string]*tcpConn // work dir + name
}{m: map[string]*tcpConn{}}

func tcpCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) < 2 {
		ts.Fatalf("usage: tcp echo|quiet|free|dial|send|shut|read|close NAME ...")
	}
	key := ts.Getenv("WORK") + "\x00" + args[1]
	get := func() *tcpConn {
		tcpConns.Lock()
		defer tcpConns.Unlock()
		c := tcpConns.m[key]
		if c == nil {
			ts.Fatalf("no tcp connection %q", args[1])
		}
		return c
	}
	switch args[0] {
	case "echo", "quiet":
		quiet := args[0] == "quiet"
		var ln net.Listener
		var err error
		if len(args) == 3 {
			ln, err = net.Listen("unix", args[2])
		} else {
			ln, err = net.Listen("tcp", "127.0.0.1:0")
		}
		ts.Check(err)
		ts.Defer(func() { ln.Close() })
		if tl, ok := ln.Addr().(*net.TCPAddr); ok {
			ts.Setenv(args[1]+"_PORT", strconv.Itoa(tl.Port))
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					if quiet {
						_, _ = io.Copy(io.Discard, c)
						return
					}
					buf := make([]byte, 4096)
					for {
						n, err := c.Read(buf)
						if n > 0 {
							if _, err := c.Write(append([]byte("echo:"), buf[:n]...)); err != nil {
								return
							}
						}
						if err != nil {
							return
						}
					}
				}()
			}
		}()
	case "free":
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		ts.Check(err)
		ts.Setenv(args[1]+"_PORT", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
		ln.Close()
	case "dial":
		if len(args) != 3 {
			ts.Fatalf("usage: tcp dial NAME ADDR")
		}
		network := "tcp"
		if strings.Contains(args[2], "/") {
			network = "unix"
		}
		nc, err := net.DialTimeout(network, args[2], 5*time.Second)
		if err != nil {
			if neg {
				return
			}
			ts.Fatalf("tcp dial: %v", err)
		}
		if neg {
			nc.Close()
			ts.Fatalf("tcp dial: unexpected success")
		}
		c := &tcpConn{nc: nc, done: make(chan struct{})}
		tcpConns.Lock()
		tcpConns.m[key] = c
		tcpConns.Unlock()
		ts.Defer(func() { nc.Close() })
		go func() {
			defer close(c.done)
			buf := make([]byte, 4096)
			for {
				n, err := nc.Read(buf)
				c.mu.Lock()
				c.data = append(c.data, buf[:n]...)
				if err != nil {
					c.end = err
					c.mu.Unlock()
					return
				}
				c.mu.Unlock()
			}
		}()
	case "send":
		_, err := get().nc.Write([]byte(args[2]))
		ts.Check(err)
	case "shut":
		c := get()
		if cw, ok := c.nc.(interface{ CloseWrite() error }); ok {
			ts.Check(cw.CloseWrite())
		}
	case "read":
		wait, err := time.ParseDuration(args[2])
		ts.Check(err)
		c := get()
		select {
		case <-c.done:
		case <-time.After(wait):
		}
		c.mu.Lock()
		data, end := c.data, c.end
		c.data, c.end = nil, nil
		c.mu.Unlock()
		var out strings.Builder
		if len(data) > 0 {
			fmt.Fprintf(&out, "data %s\n", strconv.Quote(string(data)))
		}
		switch {
		case end == nil:
		case errors.Is(end, io.EOF):
			out.WriteString("eof\n")
		default:
			out.WriteString("reset\n")
		}
		writeStdout(ts, out.String())
	case "close":
		get().nc.Close()
	case "ends":
		wait, err := time.ParseDuration(args[2])
		ts.Check(err)
		nc, err := net.DialTimeout("tcp", args[1], 5*time.Second)
		if err != nil {
			writeStdout(ts, "ended\n")
			return
		}
		defer nc.Close()
		_ = nc.SetReadDeadline(time.Now().Add(wait))
		_, err = nc.Read(make([]byte, 1))
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			writeStdout(ts, "open\n")
			return
		}
		writeStdout(ts, "ended\n")
	default:
		ts.Fatalf("tcp: unknown operation %q", args[0])
	}
}
