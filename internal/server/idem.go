// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// idemMethods are the creation methods that take an idempotency_key
// (TREE-M-IDEM-001).
var idemMethods = map[string]bool{
	"session.open_items": true,
	"session.create":     true,
	"session.new_window": true,
	"session.new_split":  true,
	"session.new_layer":  true,
	"session.new_block":  true,
}

const (
	idemTTL = 10 * time.Minute // TREE-M-IDEM-001, measured from the first success
	idemMax = 1024             // shared across methods and sessions
)

type idemKey struct {
	uid         int
	method, key string
}

// idemEntry is one key's first call: done closes when it ends, and res
// holds its reply once it succeeded.
type idemEntry struct {
	done chan struct{}
	res  json.RawMessage
	at   time.Time
}

type idemCache struct {
	mu sync.Mutex
	m  map[idemKey]*idemEntry
}

// idempotent runs h once per principal, method and key: a repeat gets the
// first successful reply, whatever its arguments or session, and one that
// arrives while the first is running waits for it. A failed call is
// forgotten, so the next one runs (TREE-M-IDEM-001, observed).
func (s *Server) idempotent(c *conn, method string, payload json.RawMessage, run func() (any, *proto.Error)) (any, *proto.Error) {
	var req struct {
		Key string `json:"idempotency_key"`
	}
	if c == nil || !idemMethods[method] || json.Unmarshal(payload, &req) != nil || req.Key == "" {
		return run()
	}
	k := idemKey{c.principal.UID, method, req.Key}
	ic := &s.idem
	for {
		ic.mu.Lock()
		if ic.m == nil {
			ic.m = map[idemKey]*idemEntry{}
		}
		e := ic.m[k]
		if e != nil && e.res != nil && time.Since(e.at) > idemTTL {
			delete(ic.m, k)
			e = nil
		}
		if e == nil {
			e = &idemEntry{done: make(chan struct{})}
			ic.m[k] = e
			ic.mu.Unlock()
			return s.idemRun(k, e, run)
		}
		ic.mu.Unlock()
		<-e.done
		ic.mu.Lock()
		res := e.res
		ic.mu.Unlock()
		if res != nil {
			return res, nil
		}
		// The first call failed and left; try again, perhaps as the first.
	}
}

// idemRun runs the first call for k. Its waiters are let go however it
// ends, a panic included.
func (s *Server) idemRun(k idemKey, e *idemEntry, run func() (any, *proto.Error)) (any, *proto.Error) {
	var raw json.RawMessage
	defer s.idemDone(k, e, &raw)
	out, perr := run()
	if perr == nil {
		raw, _ = json.Marshal(out)
	}
	if raw == nil {
		return out, perr
	}
	return raw, nil
}

// idemDone keeps the reply *raw of k's first call, or forgets the call when
// it has none, and wakes its waiters.
func (s *Server) idemDone(k idemKey, e *idemEntry, raw *json.RawMessage) {
	ic := &s.idem
	ic.mu.Lock()
	defer ic.mu.Unlock()
	defer close(e.done)
	if *raw == nil {
		delete(ic.m, k)
		return
	}
	e.res, e.at = *raw, time.Now()
	// Only finished replies count towards the limit: a call still running
	// holds no reply yet (TREE-M-IDEM-001).
	done := 0
	var oldest idemKey
	var t time.Time
	for kk, ee := range ic.m {
		if ee.res != nil {
			done++
			if t.IsZero() || ee.at.Before(t) {
				oldest, t = kk, ee.at
			}
		}
	}
	if done > idemMax {
		delete(ic.m, oldest)
	}
}
