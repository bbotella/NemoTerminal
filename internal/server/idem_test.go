// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"strconv"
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

// covers: TREE-M-IDEM-001
func TestIdempotentCreationRetention(t *testing.T) {
	for _, fill := range []string{"session.new_window", "session.new_block"} {
		t.Run(fill, func(t *testing.T) {
			s := &Server{}
			c := &conn{principal: Principal{UID: 501}}
			calls := 0
			call := func(n int, wantNew bool) {
				t.Helper()
				method := fill
				if n == 1 {
					method = "session.new_window"
				}
				payload := json.RawMessage(`{"idempotency_key":"trial-` + strconv.Itoa(n) + `"}`)
				before := calls
				_, err := s.idempotent(c, method, payload, func() (any, *proto.Error) {
					calls++
					return o("n", calls), nil
				})
				if err != nil {
					t.Fatalf("key %d: %v", n, err)
				}
				if created := calls != before; created != wantNew {
					t.Fatalf("key %d after %d creations: created=%t, want %t", n, before, created, wantNew)
				}
			}
			for n := 1; n <= 1024; n++ {
				call(n, true)
			}
			call(1, false) // Replay does not move it to the front.
			call(1025, true)
			call(2, false)
			call(1, true)
		})
	}
}

// covers: TREE-M-IDEM-001
func TestIdempotentCreationTimeLimit(t *testing.T) {
	for _, age := range []time.Duration{599 * time.Second, 601 * time.Second} {
		t.Run(age.String(), func(t *testing.T) {
			s := &Server{}
			c := &conn{principal: Principal{UID: 501}}
			const method = "session.new_window"
			payload := json.RawMessage(`{"idempotency_key":"one"}`)
			calls := 0
			call := func() {
				t.Helper()
				_, err := s.idempotent(c, method, payload, func() (any, *proto.Error) {
					calls++
					return o("n", calls), nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			call()
			// Age a completed entry. No real-time wait is needed.
			key := idemKey{uid: c.principal.UID, method: method, key: "one"}
			first := time.Now().Add(-age)
			s.idem.m[key].at = first
			call()
			if age < 10*time.Minute {
				if calls != 1 || !s.idem.m[key].at.Equal(first) {
					t.Fatal("replay should preserve the original creation time")
				}
			} else if calls != 2 {
				t.Fatal("a key older than ten minutes should create again")
			}
			call()
			if calls > 2 {
				t.Fatal("the repeated creation should have been remembered")
			}
		})
	}
}

// covers: TREE-M-IDEM-001
func TestIdempotentRunningCallNotCounted(t *testing.T) {
	s := &Server{}
	c := &conn{principal: Principal{UID: 501}}
	const method = "session.new_window"
	release, started := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.idempotent(c, method, json.RawMessage(`{"idempotency_key":"held"}`), func() (any, *proto.Error) {
			close(started)
			<-release
			return o("n", 0), nil
		})
	}()
	<-started
	calls := 0
	call := func(n int) {
		t.Helper()
		payload := json.RawMessage(`{"idempotency_key":"k-` + strconv.Itoa(n) + `"}`)
		if _, err := s.idempotent(c, method, payload, func() (any, *proto.Error) {
			calls++
			return o("n", calls), nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for n := 1; n <= 1024; n++ {
		call(n)
	}
	before := calls
	call(1) // 1024 finished replies: the running call must not push k-1 out
	close(release)
	<-done
	if calls != before {
		t.Fatal("a call still running counted towards the limit")
	}
}
