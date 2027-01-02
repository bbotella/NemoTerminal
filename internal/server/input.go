// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type inputPart struct {
	Text  *string `json:"text"`
	Paste *string `json:"paste"`
	Key   *string `json:"key"`
}

// input validates every part before sending anything. One queue entry
// keeps an Enter key together with the paste that it submits.
func (t *termBlock) input(c *conn, raw json.RawMessage) (any, *proto.Error) {
	var a struct {
		Parts []inputPart `json:"parts"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if len(a.Parts) == 0 {
		return nil, proto.Errorf("bad_request", "invalid input: parts is empty")
	}
	bracketed := t.modesOn(2004)[2004]
	var buf []byte
	for i, p := range a.Parts {
		switch {
		case p.Text != nil && p.Paste == nil && p.Key == nil:
			buf = append(buf, *p.Text...)
		case p.Paste != nil && p.Text == nil && p.Key == nil:
			buf = append(buf, pasteBytes(*p.Paste, bracketed)...)
		case p.Key != nil && p.Paste == nil && p.Text == nil:
			k, err := clientcore.ParseKey(*p.Key)
			if err != nil {
				return nil, proto.Errorf("bad_request", "invalid input: parts[%d]: key %q: %v", i, *p.Key, err)
			}
			for _, action := range []string{"press", "release"} {
				buf = append(buf, t.keyBytes(keyenc.Key(k.WithAction(action)))...)
			}
		default:
			return nil, proto.Errorf("bad_request", "invalid input: parts[%d] must have exactly one of text, paste, or key", i)
		}
	}
	if len(buf) == 0 {
		return o("bytes_written", 0), nil
	}
	n, err := t.writeFrom(c, buf)
	if err != nil {
		return nil, proto.Errorf("block_unavailable", "%v", err)
	}
	return o("bytes_written", n), nil
}
