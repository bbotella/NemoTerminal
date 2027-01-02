// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// The plugin providing an action may start after init.lua. Retain both
// interpretations until the server can resolve the name.
type blockNotation struct {
	key                  string
	appError, blockError string
}

func parseTargetKey(input string, action bool) (ParsedKey, blockNotation, error) {
	pk, err := ParseKey(input)
	if !action || err == nil && (pk.Mode != "" || len(pk.Keys) != 1) {
		return pk, blockNotation{}, err
	}
	block, e := clientcore.BlockKey(input, true)
	n := blockNotation{key: block}
	if e != nil {
		if err != nil {
			return pk, n, err
		}
		n.blockError = e.Error()
	} else if err != nil {
		n.appError = err.Error()
		pk = ParsedKey{Keys: []string{block}}
	}
	return pk, n, nil
}

func (n blockNotation) target(pk ParsedKey, block bool) (ParsedKey, string) {
	if block {
		if n.key != "" {
			return ParsedKey{Keys: []string{n.key}}, ""
		}
		return pk, n.blockError
	}
	return pk, n.appError
}

func (n blockNotation) sameTarget(other blockNotation, action string) bool {
	// An unbind naming a block action must preserve case. Ordinary
	// application bindings are compared in normalized form.
	return !strings.Contains(action, ".") || n.key == "" || other.key == "" || n.key == other.key
}

// BlockKey returns a single key addressable by a running block.
// Bindings for key sequences and modes are handled by the client.
func (n blockNotation) BlockKey() string { return n.key }

func (b *Binding) forKeymap(block bool, source string) (KeymapBinding, *Diagnostic) {
	key, msg := b.target(b.Key, block)
	if msg != "" {
		if !block {
			msg = fmt.Sprintf("%s: %q is not a block action", msg, b.Action)
		}
		return KeymapBinding{}, &Diagnostic{Severity: "error", Source: source, Key: key.Display(), Action: b.Action, Message: msg}
	}
	binding := KeymapBinding{Keys: key.Keys, Mode: key.Mode, Action: b.ActionName(), Args: b.Args, Source: source}
	if block && b.key != "" {
		binding.BlockType = creatorPrefix(b.Action)
	}
	return binding, nil
}

func removesDefault(r *Removal, blocks map[string][]ActionKey) bool {
	if r.Action == "" || r.key == "" {
		return false
	}
	return slices.ContainsFunc(blocks[r.Action], func(k ActionKey) bool { return k.Key == r.key })
}

func bindingSignature(b KeymapBinding) string {
	data, _ := json.Marshal([]any{b.Action, b.Mode, b.Keys, b.Args})
	return string(data)
}

func creatorPrefix(action string) string {
	if i := strings.LastIndexByte(action, '.'); i > 0 {
		return action[:i]
	}
	return ""
}

func (b *KeymapBinding) resolveBlock() error {
	if b.Mode != "" || len(b.Keys) != 1 {
		return nil
	}
	key, err := clientcore.BlockKey(b.Keys[0], true)
	if err != nil {
		return err
	}
	b.Keys = []string{key}
	b.BlockType = creatorPrefix(b.Action)
	return nil
}
