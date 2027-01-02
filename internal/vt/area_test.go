// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"encoding/json"
	"testing"
)

// covers: TERM-AREA-001
func TestArea(t *testing.T) {
	term := newTerm(t, 10, 3, "HISTORY\r\nabcdef\r\nghijkl\r\nmnopqr")
	for _, tc := range []struct{ raw, want string }{
		{`{"from":{"tag":"active","x":2},"to":{"tag":"active","x":3,"y":1}}`, "cdef\nghij"},
		{`{"from":{"tag":"active","x":3,"y":1},"to":{"tag":"active","x":2},"rectangle":true}`, "cd\nij"},
		{`{"from":{"tag":"history","x":2},"to":{"tag":"screen","x":3}}`, "ST"},
		{`{"from":{"tag":"active","x":2,"y":2},"to":"cursor"}`, "opqr"},
		{`{"to":{"tag":"screen","x":3}}`, "HIST"},
	} {
		var a Area
		if err := json.Unmarshal([]byte(tc.raw), &a); err != nil {
			t.Fatal(err)
		}
		if got := format(t, term, FormatOptions{Area: &a, Trim: true}); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.raw, got, tc.want)
		}
	}
	for _, raw := range []string{`"bad"`, `{}`, `{"tag":"history","y":1}`, `{"tag":"active","x":10}`} {
		if _, err := term.Format(FormatOptions{Area: &Area{From: json.RawMessage(raw)}}); err == nil {
			t.Errorf("%s: accepted invalid area", raw)
		}
	}
}
