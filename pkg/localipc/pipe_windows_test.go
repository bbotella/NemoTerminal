// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package localipc

import (
	"context"
	"io"
	"os"
	"testing"
	"time"
)

// covers: WIN-PIPE-001
func TestWindowsAccountPipe(t *testing.T) {
	a := Address(t.TempDir())
	b := Address(t.TempDir())
	if a == b || !ValidPipe(a) || ValidPipe(`\\host\pipe\other`) || ValidPipe(`\\.\pipe\..\other`) {
		t.Fatalf("invalid names %q %q", a, b)
	}
	l, err := Listen(a)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if dup, err := Listen(a); err == nil {
		dup.Close()
		t.Fatal("duplicate listener")
	}
	result := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			_, pid, e := Client(c)
			if e == nil && pid != os.Getpid() {
				t.Errorf("client pid = %d", pid)
			}
			if e != nil {
				err = e
			} else {
				_, err = c.Write([]byte("ready"))
			}
		}
		result <- err
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 5)
	_, err = io.ReadFull(c, buf)
	if e := <-result; e != nil {
		t.Fatal(e)
	}
	if err != nil || string(buf) != "ready" {
		t.Fatalf("pipe %q: %v", buf, err)
	}
}
