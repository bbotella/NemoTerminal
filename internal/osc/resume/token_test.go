// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"reflect"
	"strings"
	"testing"
)

// covers: OSC7577-TOKEN-001
func TestNewToken(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		tok, err := NewToken()
		if err != nil {
			t.Fatal(err)
		}
		if len(tok) != 43 || !ValidToken(tok) {
			t.Fatalf("bad token %q", tok)
		}
		if seen[tok] {
			t.Fatal("duplicate token")
		}
		seen[tok] = true
	}
}

func TestValidToken(t *testing.T) {
	cases := []struct {
		tok  string
		want bool
	}{
		// covers: OSC7577-TOKEN-001
		{strings.Repeat("a", 21), false},
		// covers: OSC7577-TOKEN-001
		{strings.Repeat("a", 22), true},
		// covers: OSC7577-TOKEN-001
		{strings.Repeat("Z", 64), true},
		// covers: OSC7577-TOKEN-001
		{strings.Repeat("a", 65), false},
		// covers: OSC7577-TOKEN-001
		{"dummy-token-replace-me", true},
		// covers: OSC7577-TOKEN-001
		{"Az09_-Az09_-Az09_-Az09", true},
		// covers: OSC7577-TOKEN-001
		{"dummy+token/replace=me", false},
		// covers: OSC7577-TOKEN-001
		{"dummy token replace me", false},
		// covers: OSC7577-TOKEN-001
		{"", false},
	}
	for _, c := range cases {
		if got := ValidToken(c.tok); got != c.want {
			t.Errorf("ValidToken(%q) = %v", c.tok, got)
		}
	}
}

func TestPaneEnv(t *testing.T) {
	cases := []struct {
		name string
		base []string
		tok  string
		want []string
	}{
		// covers: OSC7577-TOKEN-002
		{"sets token", []string{"HOME=/h"}, "tok-aaaaaaaaaaaaaaaaaaaa", []string{"HOME=/h", "OSC7577_TOKEN=tok-aaaaaaaaaaaaaaaaaaaa"}},
		// covers: OSC7577-TOKEN-003
		{"drops inherited", []string{"OSC7577_TOKEN=outer", "A=1", "OSC7577_TOKEN=again", "OSC7577_TOKEN"}, "inner-aaaaaaaaaaaaaaaaaa", []string{"A=1", "OSC7577_TOKEN=inner-aaaaaaaaaaaaaaaaaa"}},
		// covers: OSC7577-TOKEN-003
		{"no token no var", []string{"OSC7577_TOKEN=outer", "OSC7577_TOKENX=keep"}, "", []string{"OSC7577_TOKENX=keep"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := append([]string(nil), c.base...)
			if got := PaneEnv(c.base, c.tok); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %q", got)
			}
			if !reflect.DeepEqual(in, c.base) {
				t.Fatal("base modified")
			}
		})
	}
}

// covers: OSC7577-TOKEN-002, OSC7577-SEC-001
func TestTokenPerPane(t *testing.T) {
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b {
		t.Fatal("two panes share a token")
	}
	body := Sign([]byte("pid=1:time=1795543200:clear=1"), a)
	if _, o := Verify(body, a, docNow); o != Accepted {
		t.Fatal("own pane did not accept")
	}
	// The same bytes replayed into another pane (or a restarted pane) are ignored.
	if _, o := Verify(body, b, docNow); o != Ignored {
		t.Fatal("other pane did not ignore")
	}
}
