// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"testing"
)

// Once a block starts closing, no new rex.data.terminal.v1 connection
// registers, even before its engine is gone.
//
// covers: DATA-TERM-007
func TestRexSubscribeAfterEnd(t *testing.T) {
	tb := &termBlock{}
	tb.endRexStreams(closeBlockClosed, reasonBlockClosed)
	if _, _, err := tb.subscribeRex(nil, 1); !errors.Is(err, errBlockEnded) {
		t.Fatalf("subscribeRex after the end: %v, want errBlockEnded", err)
	}
}

// A block that closes sends what each rex.data.terminal.v1 connection has
// queued first: the program's last output and child_exited come before
// the close (DATA-TERM-006, DATA-TERM-007).
//
// covers: DATA-TERM-007
func TestRexCloseAfterQueued(t *testing.T) {
	sub := newSubscriber()
	sub.rex = true
	sub.push([]byte("last words"))
	sub.pushEvent([]byte("child_exited"))
	sub.waiting = [][]byte{[]byte("never placed")}
	tb := &termBlock{subs: map[*subscriber]bool{sub: true}}
	tb.endRexStreams(closeBlockClosed, reasonBlockClosed)
	segs, code, reason := sub.takeSegs()
	if len(segs) != 2 || string(segs[0].data) != "last words" || !segs[1].event || code != closeBlockClosed || reason != reasonBlockClosed {
		t.Fatalf("segs %+v, close %d %q", segs, code, reason)
	}
	if sub.waiting != nil {
		t.Error("a waiting event was kept")
	}
}
