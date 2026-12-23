// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: TREE-M-IDEM-001
func TestIdempotentConcurrentCallsRunOnce(t *testing.T) {
	s := &Server{}
	c := &conn{principal: Principal{UID: 501}}
	payload := json.RawMessage(`{"idempotency_key":"k1"}`)
	var runs atomic.Int32
	release := make(chan struct{})
	run := func() (any, *proto.Error) {
		n := runs.Add(1)
		<-release
		return o("n", n), nil
	}
	const callers = 8
	got := make([]string, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, perr := s.idempotent(c, "session.new_window", payload, run)
			if perr != nil {
				t.Errorf("caller %d: %v", i, perr)
				return
			}
			b, _ := json.Marshal(out)
			got[i] = string(b)
		}()
	}
	time.Sleep(50 * time.Millisecond) // let every caller arrive
	close(release)
	wg.Wait()
	if n := runs.Load(); n != 1 {
		t.Fatalf("ran %d times, want 1", n)
	}
	for i, g := range got {
		if g != `{"n":1}` {
			t.Fatalf("caller %d got %s", i, g)
		}
	}
	// Another principal, another method or another key runs again.
	other := &conn{principal: Principal{UID: 502}}
	if _, perr := s.idempotent(other, "session.new_window", payload, run); perr != nil || runs.Load() != 2 {
		t.Fatalf("other principal: runs=%d err=%v", runs.Load(), perr)
	}
	if _, perr := s.idempotent(c, "session.new_split", payload, run); perr != nil || runs.Load() != 3 {
		t.Fatalf("other method: runs=%d err=%v", runs.Load(), perr)
	}
}

// covers: TREE-M-IDEM-001
func TestIdempotentFailureAndPanicAreForgotten(t *testing.T) {
	s := &Server{}
	c := &conn{principal: Principal{UID: 501}}
	payload := json.RawMessage(`{"idempotency_key":"k2"}`)
	fail := func() (any, *proto.Error) { return nil, proto.Errorf("bad_request", "no") }
	if _, perr := s.idempotent(c, "session.create", payload, fail); perr == nil {
		t.Fatal("failure was not returned")
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = s.idempotent(c, "session.create", payload, func() (any, *proto.Error) { panic("boom") })
	}()
	out, perr := s.idempotent(c, "session.create", payload, func() (any, *proto.Error) { return o("ok", true), nil })
	if perr != nil {
		t.Fatal(perr)
	}
	if b, _ := json.Marshal(out); string(b) != `{"ok":true}` {
		t.Fatalf("got %s", b)
	}
	// Methods without the key, and calls without a key, always run.
	var runs int
	count := func() (any, *proto.Error) { runs++; return o(), nil }
	for range 2 {
		_, _ = s.idempotent(c, "session.focus_window", payload, count)
		_, _ = s.idempotent(c, "session.create", json.RawMessage(`{}`), count)
	}
	if runs != 4 {
		t.Fatalf("runs = %d, want 4", runs)
	}
}
