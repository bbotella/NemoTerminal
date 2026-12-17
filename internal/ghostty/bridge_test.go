// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// fake records scripts and answers with numbered IDs.
type fake struct {
	scripts []string
	n       int
}

func (f *fake) Run(_ context.Context, s string) (string, error) {
	f.scripts = append(f.scripts, s)
	f.n++
	switch {
	case strings.Contains(s, "new window"):
		return fmt.Sprintf("W%d\tT%d\tS%d", f.n, f.n, f.n), nil
	case strings.Contains(s, "new tab"):
		return fmt.Sprintf("T%d\tS%d", f.n, f.n), nil
	case strings.Contains(s, "split terminal"):
		return fmt.Sprintf("S%d", f.n), nil
	}
	return "", nil
}

var reSplit = regexp.MustCompile(`split terminal id "(S\d+)" direction (\w+)`)

func (f *fake) splits() []string {
	var out []string
	for _, s := range f.scripts {
		if m := reSplit.FindStringSubmatch(s); m != nil {
			out = append(out, m[1]+" "+m[2])
		}
	}
	return out
}

func newBridge(f *fake) *Bridge {
	return &Bridge{G: Ghostty{S: f}, Attach: func(id string) Surface {
		return Surface{Command: []string{"/usr/local/bin/nemo", "attach", "-b", id}}
	}}
}

const viewJSON = `{"session_id":"session:1","active_window_id":"window:2","windows":[
 {"window_id":"window:1","layers":[{"kind":"tiled","layout":{"split":{"direction":"horizontal","ratio":0.5,
   "before":{"block_id":"a"},
   "after":{"split":{"direction":"vertical","ratio":0.7,"before":{"block_id":"b"},"after":{"block_id":"c"}}}}}}]},
 {"window_id":"window:2","layers":[{"kind":"tiled","layout":{"block_id":"d"}}]}]}`

// covers: GHOSTTY-MIRROR-001
func TestMirrorBuildsLayout(t *testing.T) {
	f := &fake{}
	b := newBridge(f)
	v, err := ParseView([]byte(viewJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	// a is the window's first surface (S1); b splits right of a; c splits
	// below b; d is a new tab; window:2 becomes the selected tab.
	if got, want := strings.Join(f.splits(), ","), "S1 right,S2 down"; got != want {
		t.Fatalf("splits = %s, want %s", got, want)
	}
	for blk, term := range map[string]string{"a": "S1", "b": "S2", "c": "S3", "d": "S4"} {
		if got, _ := b.Terminal(blk); got != term {
			t.Errorf("block %s on %q, want %s", blk, got, term)
		}
	}
	last := f.scripts[len(f.scripts)-1]
	if !strings.Contains(last, `select tab (tab id "T4" of window id "W1")`) {
		t.Errorf("last script %q does not select the active tab", last)
	}
	if !strings.Contains(f.scripts[0], `set command of cfg to "/usr/local/bin/nemo attach -b a"`) {
		t.Errorf("first surface command wrong: %s", f.scripts[0])
	}
}

// covers: GHOSTTY-MIRROR-002
func TestMirrorGrowsNewSplit(t *testing.T) {
	f := &fake{}
	b := newBridge(f)
	v, _ := ParseView([]byte(`{"windows":[{"window_id":"w","layers":[{"kind":"tiled","layout":{"block_id":"a"}}]}]}`))
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	// a was split above: the new block is before it.
	v, _ = ParseView([]byte(`{"windows":[{"window_id":"w","layers":[{"kind":"tiled","layout":{"split":{"direction":"vertical","ratio":0.3,"before":{"block_id":"n"},"after":{"block_id":"a"}}}}]}]}`))
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.splits(), ","); got != "S1 up" {
		t.Fatalf("splits = %s, want S1 up", got)
	}
	// A second Sync with nothing new issues no commands.
	n := len(f.scripts)
	if err := b.Sync(context.Background(), v); err != nil || len(f.scripts) != n {
		t.Fatalf("idempotent sync ran %d scripts (err %v)", len(f.scripts)-n, err)
	}
}

// covers: GHOSTTY-MIRROR-001
func TestQuoting(t *testing.T) {
	got := shellJoin([]string{"/a b/nemo", "-S", "unix:///x y/s.sock", "it's"})
	want := `'/a b/nemo' -S 'unix:///x y/s.sock' 'it'\''s'`
	if got != want {
		t.Fatalf("shellJoin = %s, want %s", got, want)
	}
	if q := quote(`a"b\c`); q != `"a\"b\\c"` {
		t.Fatalf("quote = %s", q)
	}
}
