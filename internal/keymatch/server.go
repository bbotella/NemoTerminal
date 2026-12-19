// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keymatch

import (
	"context"
	"encoding/json"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// What every client that takes keys shares: getting its keymap from the
// server, and performing the server-side part of a binding
// (ATTACH-KEYS-001, -003). attach -b and the terminal UI both use it.

// Actions every key-taking client performs itself.
const (
	// ActionForward hands the key to the server's Lua (client.key).
	ActionForward = "client.key.forward"
	// ActionSendKey types a key into the pane.
	ActionSendKey = "pane.send_key"
)

// ServerKeymap is the part of client.keymap a client reads.
type ServerKeymap struct {
	Keymap
	Actions []struct {
		Name string `json:"name"`
	} `json:"actions"`
}

// FetchKeymap asks the server for this client's keymap, with every server
// action. own names actions the client performs itself, which the matcher
// treats as performable too.
func FetchKeymap(ctx context.Context, c *clientcore.Conn, own ...string) (ServerKeymap, *Matcher, error) {
	var km ServerKeymap
	if err := c.Call(ctx, "client.keymap", map[string]any{"server_actions": "all"}, &km); err != nil {
		return km, nil, err
	}
	can := map[string]bool{ActionForward: true, ActionSendKey: true}
	for _, a := range own {
		can[a] = true
	}
	for _, a := range km.Actions {
		can[a.Name] = true
	}
	return km, New(km.Keymap, func(a string) bool { return can[a] }), nil
}

// PerformServer performs a binding whose action the server, or the pane,
// carries out, for the pane blockID of sessionID. For pane.send_key it
// returns the bytes to type into the pane instead of calling anything.
// Errors of the action itself are not returned: the key is used up, as
// in an app.
func PerformServer(ctx context.Context, c *clientcore.Conn, sessionID, blockID string, k keyenc.Key, res Result) (input []byte) {
	b := res.Binding
	switch b.Action {
	case ActionForward:
		req := map[string]any{"session_id": sessionID, "block_id": blockID, "key": k}
		if len(res.Prefix) > 0 {
			req["prefix"] = res.Prefix
		}
		_ = c.Call(ctx, "client.key", req, nil)
	case ActionSendKey:
		var args struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(b.Args, &args)
		if ev, err := clientcore.ParseKey(args.Key); err == nil {
			return keyenc.Encode(keyenc.Key(ev))
		}
	default:
		req := map[string]any{"action": b.Action, "session_id": sessionID, "block_id": blockID}
		if len(b.Args) > 0 {
			req["args"] = b.Args
		}
		_ = c.Call(ctx, "client.action", req, nil)
	}
	return nil
}
