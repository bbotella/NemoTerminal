// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"testing"
)

// TestSubscriberLimitIsBytes checks that the back-pressure limit counts
// bytes, not reads: 100,000 reads of 20 bytes (about 2 MiB, the way some
// kernels hand over a program's output) stay queued, and come out in order
// as one run; only passing 8 MiB closes the connection.
//
// covers: DATA-TERM-003
func TestSubscriberLimitIsBytes(t *testing.T) {
	sub := newSubscriber()
	var want bytes.Buffer
	for i := 0; i < 100000; i++ {
		p := []byte{byte(i), byte(i >> 8), 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm', 'n', 'o', 'p', 'q', 'r'}
		if !sub.push(p) {
			t.Fatalf("closed after %d reads (%d bytes)", i, want.Len())
		}
		want.Write(p)
	}
	data, closed, overflow := sub.take()
	if closed || overflow || !bytes.Equal(data, want.Bytes()) {
		t.Fatalf("take: %d bytes (want %d), closed %v, overflow %v", len(data), want.Len(), closed, overflow)
	}
	big := make([]byte, 1<<20)
	for i := 0; i < 8; i++ {
		if !sub.push(big) {
			t.Fatalf("closed at %d MiB", i)
		}
	}
	if sub.push([]byte("x")) {
		t.Fatal("still open past 8 MiB")
	}
	if data, closed, overflow := sub.take(); len(data) != 0 || !closed || !overflow {
		t.Fatalf("after overflow: %d bytes, closed %v, overflow %v", len(data), closed, overflow)
	}
}

// TestSubscriberCloseKeepsQueued checks that closing after the last output
// still hands over what is queued (ATTACH-EXIT-001: EXIT comes after it).
//
// covers: DATA-TERM-003
func TestSubscriberCloseKeepsQueued(t *testing.T) {
	sub := newSubscriber()
	sub.push([]byte("last words"))
	sub.close()
	if data, closed, overflow := sub.take(); string(data) != "last words" || !closed || overflow {
		t.Fatalf("got %q, closed %v, overflow %v", data, closed, overflow)
	}
}

// TestRexSubscriberSegments checks the queue of a rex.data.terminal.v1
// connection: output runs are joined, each event stays a message of its
// own, and passing 8 MiB closes the connection with 1013.
//
// covers: DATA-TERM-003, DATA-TERM-004
func TestRexSubscriberSegments(t *testing.T) {
	sub := newSubscriber()
	sub.rex = true
	sub.push([]byte("ab"))
	sub.push([]byte("cd"))
	sub.pushEvent([]byte("EV"))
	sub.push([]byte("ef"))
	segs, code, _ := sub.takeSegs()
	if code != 0 || len(segs) != 3 || string(segs[0].data) != "abcd" || !segs[1].event || string(segs[2].data) != "ef" {
		t.Fatalf("segments %+v, code %d", segs, code)
	}
	big := make([]byte, 1<<20)
	for i := 0; i < 8; i++ {
		if !sub.push(big) {
			t.Fatalf("closed at %d MiB", i)
		}
	}
	if sub.push([]byte("x")) {
		t.Fatal("still open past 8 MiB")
	}
	if segs, code, reason := sub.takeSegs(); len(segs) != 0 || code != 1013 || reason != "data reconnect required" {
		t.Fatalf("after overflow: %d segments, %d %q", len(segs), code, reason)
	}
}
