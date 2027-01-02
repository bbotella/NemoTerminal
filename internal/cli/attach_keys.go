// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Key routing for attach (ATTACH-KEYS-001..004). While the keymap has
// bindings, typed input is decoded into keys and matched like an app
// client would; otherwise bytes are relayed unchanged (ATTACH-RELAY-001).

// escFlushDelay is how long a lone ESC (or an unfinished sequence) waits
// for the rest before it counts as typed by itself.
const escFlushDelay = 30 * time.Millisecond

// fetchKeymap asks the server for this client's keymap. It returns nil
// when nothing is bound, so that attach keeps the raw relay.
func fetchKeymap(ctx context.Context, c *clientcore.Conn) *keymatch.Matcher {
	km, m, err := keymatch.FetchKeymap(ctx, c)
	if err != nil || len(km.Bindings) == 0 {
		return nil
	}
	return m
}

// keyRouter turns attach input into block input and API calls.
type keyRouter struct {
	creator            string
	c                  *clientcore.Conn
	d                  *clientcore.DataConn
	sessionID, blockID string

	m   *keymatch.Matcher // nil: raw relay
	dec keyenc.Decoder
	out bytes.Buffer // block input not yet sent
}

// flush sends the buffered block input.
func (r *keyRouter) flush(ctx context.Context) error {
	if r.out.Len() == 0 {
		return nil
	}
	err := r.d.Input(ctx, r.out.Bytes())
	r.out.Reset()
	return err
}

// setMatcher switches between key routing and the raw relay.
func (r *keyRouter) setMatcher(ctx context.Context, m *keymatch.Matcher) (bool, error) {
	if r.m != nil && m != nil {
		// Active modes that the new keymap still has stay active.
		m.KeepModes(r.m)
	}
	r.m = m
	if m != nil {
		m.SetBlockType(r.creator)
	}
	if m == nil {
		return r.tokens(ctx, r.dec.Flush())
	}
	return false, nil
}

// input handles one read of typed bytes. It reports a detach.
func (r *keyRouter) input(ctx context.Context, p []byte) (bool, error) {
	if r.m == nil {
		if i := bytes.IndexByte(p, detachKey); i >= 0 {
			r.out.Write(p[:i])
			return true, r.flush(ctx)
		}
		r.out.Write(p)
		return false, r.flush(ctx)
	}
	return r.tokens(ctx, r.dec.Feed(p))
}

// tokens routes decoded input.
func (r *keyRouter) tokens(ctx context.Context, toks []keyenc.Token) (bool, error) {
	for _, t := range toks {
		if t.Kind != keyenc.TokKey || r.m == nil {
			r.out.Write(t.Raw) // pastes, mouse and other reports
			continue
		}
		k := t.Key
		if k.Key == "bracket_right" && k.Mods == "ctrl" && k.Action != "release" {
			return true, r.flush(ctx)
		}
		if k.Action == "release" {
			r.out.Write(t.Raw)
			continue
		}
		res := r.m.Key(k)
		switch res.Kind {
		case keymatch.Pass:
			r.out.Write(t.Raw)
		case keymatch.Perform:
			if err := r.perform(ctx, k, res); err != nil {
				return false, err
			}
		}
	}
	return false, r.flush(ctx)
}

// perform runs a bound action (ATTACH-KEYS-003). Errors from the action
// itself are not fatal: the key is used up, as in an app.
func (r *keyRouter) perform(ctx context.Context, k keyenc.Key, res keymatch.Result) error {
	// Keys typed before this one reach the block first.
	if err := r.flush(ctx); err != nil {
		return err
	}
	r.out.Write(keymatch.PerformServer(ctx, r.c, r.sessionID, r.blockID, k, res))
	return nil
}

// runInput reads typed input until detach or an error, routing it through
// r. keymaps delivers a new matcher (or nil) after each keymap_changed.
func (r *keyRouter) runInput(ctx context.Context, chunks <-chan []byte, keymaps <-chan *keymatch.Matcher) error {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		var detach bool
		var err error
		select {
		case p, ok := <-chunks:
			if !ok {
				_, _ = r.tokens(ctx, r.dec.Flush())
				return errDetached
			}
			detach, err = r.input(ctx, p)
		case m := <-keymaps:
			detach, err = r.setMatcher(ctx, m)
		case <-timer.C:
			detach, err = r.tokens(ctx, r.dec.Flush())
		case <-ctx.Done():
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if detach {
			return errDetached
		}
		if r.dec.Pending() {
			timer.Reset(escFlushDelay)
		}
	}
}

// watchKeymap refreshes the matcher when the server's config changes.
func watchKeymap(ctx context.Context, c *clientcore.Conn, keymaps chan<- *keymatch.Matcher) {
	for ev := range c.Events() {
		var e struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(ev.Payload, &e) != nil || e.Type != "keymap_changed" {
			continue
		}
		select {
		case keymaps <- fetchKeymap(ctx, c):
		case <-ctx.Done():
			return
		}
	}
}
