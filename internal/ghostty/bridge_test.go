// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func newBridge(f *Fake) *Bridge {
	return &Bridge{G: Ghostty{S: f}, Attach: func(id string) Surface {
		return Surface{Command: []string{"/usr/local/bin/nemo", "attach", "-b", id}}
	}}
}

// doSync parses a view and syncs it, returning the commands it issued.
func doSync(t *testing.T, f *Fake, b *Bridge, view string) string {
	t.Helper()
	before := len(f.Commands())
	v, err := ParseView([]byte(view))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	return strings.Join(f.Commands()[before:], ",")
}

// oneWindow is a view with one session window w holding layout.
func oneWindow(layout string) string {
	return windows("", "w", layout)
}

// windows is a view of session windows given as id, layout pairs.
func windows(active string, pairs ...string) string {
	var ws []string
	for i := 0; i < len(pairs); i += 2 {
		ws = append(ws, fmt.Sprintf(`{"window_id":%q,"layers":[{"kind":"tiled","layout":%s}]}`, pairs[i], pairs[i+1]))
	}
	return fmt.Sprintf(`{"session_id":"session:1","active_window_id":%q,"windows":[%s]}`, active, strings.Join(ws, ","))
}

func leaf(id string) string { return fmt.Sprintf(`{"block_id":%q}`, id) }

func split(dir, before, after string) string {
	return fmt.Sprintf(`{"split":{"direction":%q,"ratio":0.5,"before":%s,"after":%s}}`, dir, before, after)
}

func wantTerms(t *testing.T, b *Bridge, want map[string]string) {
	t.Helper()
	for blk, term := range want {
		got, ok := b.Terminal(blk)
		if term == "" && ok {
			t.Errorf("block %s still mapped to %s", blk, got)
		} else if term != "" && got != term {
			t.Errorf("block %s on %q, want %s", blk, got, term)
		}
	}
}

const viewJSON = `{"session_id":"session:1","active_window_id":"window:2","windows":[
 {"window_id":"window:1","layers":[{"kind":"tiled","layout":{"split":{"direction":"horizontal","ratio":0.5,
   "before":{"block_id":"a"},
   "after":{"split":{"direction":"vertical","ratio":0.7,"before":{"block_id":"b"},"after":{"block_id":"c"}}}}}}]},
 {"window_id":"window:2","layers":[{"kind":"tiled","layout":{"block_id":"d"}}]}]}`

// covers: GHOSTTY-MIRROR-001
func TestMirrorBuildsLayout(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	// a is the window's first surface (S1); b splits right of a; c splits
	// below b; d is a new tab; window:2 becomes the selected tab.
	got := doSync(t, f, b, viewJSON)
	if want := "window,split S1 right,split S2 down,tab W1,select T2"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	wantTerms(t, b, map[string]string{"a": "S1", "b": "S2", "c": "S3", "d": "S4"})
	if !strings.Contains(f.Scripts()[0], `set command of cfg to "/usr/local/bin/nemo attach -b a"`) {
		t.Errorf("first surface command wrong: %s", f.Scripts()[0])
	}
}

// covers: GHOSTTY-MIRROR-002
func TestMirrorGrowsNewSplit(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, oneWindow(leaf("a")))
	// a was split above: the new block is before it.
	v := oneWindow(split("vertical", leaf("n"), leaf("a")))
	if got, want := doSync(t, f, b, v), "list,split S1 up"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	// Re-reading an unchanged view issues no commands, nor does a change of
	// ratios alone.
	if got := doSync(t, f, b, v); got != "" {
		t.Fatalf("unchanged view ran %s", got)
	}
	if got := doSync(t, f, b, strings.Replace(v, "0.5", "0.2", 1)); got != "" {
		t.Fatalf("ratio change ran %s", got)
	}
}

// covers: GHOSTTY-MIRROR-002
func TestMirrorRebuildsGroupSplit(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, oneWindow(split("vertical", leaf("a"), leaf("b"))))
	// c is split right of the group a/b. Splitting b would give a/(b|c), so
	// the tab is opened again with (a/b)|c and the old tab closed.
	got := doSync(t, f, b, oneWindow(split("horizontal", split("vertical", leaf("a"), leaf("b")), leaf("c"))))
	if want := "list,tab W1,split S3 right,split S3 down,close T1"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	wantTerms(t, b, map[string]string{"a": "S3", "b": "S5", "c": "S4"})
	if tab, _ := b.Tab("w"); tab != "T2" {
		t.Errorf("tab = %s, want T2", tab)
	}
}

// covers: GHOSTTY-CLOSE-001
func TestCloseBlockForgotten(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, windows("", "w", split("horizontal", leaf("a"), leaf("b")), "x", leaf("c")))
	// b closes on the server and window x goes away: the bridge closes b's
	// ended surface (Ghostty 1.4 leaves it open) and x's tab, and forgets
	// them.
	if got := doSync(t, f, b, oneWindow(leaf("a"))); got != "list,close-ended S2,close T2" {
		t.Fatalf("commands = %s, want list,close-ended S2,close T2", got)
	}
	wantTerms(t, b, map[string]string{"a": "S1", "b": "", "c": ""})
	if _, ok := b.Tab("x"); ok {
		t.Error("tab of the closed window is still known")
	}
}

// covers: GHOSTTY-CLOSE-003
func TestEndedSurfaceClosedOnceItsAttachEnds(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, oneWindow(split("horizontal", leaf("a"), leaf("b"))))
	// b's attach is still ending when the view drops b: the bridge waits for
	// it before closing the surface.
	f.SetRunning("S2", true)
	go func() {
		time.Sleep(closeWait + closeWait/2)
		f.SetRunning("S2", false)
	}()
	got := doSync(t, f, b, oneWindow(leaf("a")))
	if !strings.HasPrefix(got, "list,close-ended S2,close-ended S2") || strings.Count(got, "close-ended") >= closeTries {
		t.Fatalf("commands = %s, want the close tried again until the attach ended", got)
	}
	st, _ := f.Run(context.Background(), tell(listScript))
	if strings.Contains(st, "S2") {
		t.Fatalf("S2 is still open: %q", st)
	}
}

// covers: GHOSTTY-CLOSE-003
func TestRunningSurfaceLeftOpen(t *testing.T) {
	tries, wait := closeTries, closeWait
	closeTries, closeWait = 3, time.Millisecond
	t.Cleanup(func() { closeTries, closeWait = tries, wait })
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, oneWindow(split("horizontal", leaf("a"), leaf("b"))))
	f.SetRunning("S2", true) // never ends: never closed, so no dialog
	if got := doSync(t, f, b, oneWindow(leaf("a"))); got != "list,close-ended S2,close-ended S2,close-ended S2" {
		t.Fatalf("commands = %s", got)
	}
	st, _ := f.Run(context.Background(), tell(listScript))
	if !strings.Contains(st, "S2") {
		t.Fatal("a running surface was closed")
	}
}

// covers: GHOSTTY-CLOSE-001
func TestUserClosedSurface(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	v := oneWindow(split("horizontal", leaf("a"), leaf("b")))
	doSync(t, f, b, v)
	f.CloseTerminal("S2") // the user closes b's surface; b keeps running
	if got := doSync(t, f, b, v); got != "" {
		t.Fatalf("unchanged view ran %s", got)
	}
	// The window's tree changes (c is split below b): b is shown again.
	got := doSync(t, f, b, oneWindow(split("horizontal", leaf("a"), split("vertical", leaf("b"), leaf("c")))))
	if want := "list,split S1 right,split S3 down"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	wantTerms(t, b, map[string]string{"a": "S1", "b": "S3", "c": "S4"})
}

// covers: GHOSTTY-CLOSE-001
func TestUserClosedWindow(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, windows("", "w1", leaf("a"), "w2", leaf("b")))
	f.CloseWindow("W1")
	// w2 changes: the bridge notices the window is gone and opens a new one
	// for w2. w1 did not change, so it stays hidden.
	got := doSync(t, f, b, windows("", "w1", leaf("a"), "w2", split("horizontal", leaf("b"), leaf("c"))))
	if want := "list,window,split S3 right"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	if _, ok := b.Tab("w1"); ok {
		t.Error("tab of w1 is still known")
	}
	wantTerms(t, b, map[string]string{"a": "", "b": "S3", "c": "S4"})
	// Now w1 changes too: it becomes a tab of the new window.
	got = doSync(t, f, b, windows("w1", "w1", split("horizontal", leaf("a"), leaf("d")), "w2", split("horizontal", leaf("b"), leaf("c"))))
	if want := "list,tab W2,split S5 right,select T4"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
}

// covers: GHOSTTY-CLOSE-001
func TestUserClosedTab(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, oneWindow(split("vertical", leaf("a"), leaf("b"))))
	f.CloseTerminal("S1")
	f.CloseTerminal("S2") // the last surface of the tab: the tab and window close
	got := doSync(t, f, b, oneWindow(split("vertical", leaf("a"), split("horizontal", leaf("b"), leaf("c")))))
	if want := "list,window,split S3 down,split S4 right"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
}

// covers: GHOSTTY-MIRROR-001
func TestList(t *testing.T) {
	f := &Fake{}
	g := Ghostty{S: f}
	if _, _, _, err := g.NewWindow(context.Background(), Surface{Command: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Split(context.Background(), "S1", Right, Surface{Command: []string{"y"}}); err != nil {
		t.Fatal(err)
	}
	st, err := g.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Windows["W1"] || st.Tabs["T1"] != "W1" || st.Terms["S1"] != "T1" || st.Terms["S2"] != "T1" || len(st.Terms) != 2 {
		t.Fatalf("state = %+v", st)
	}
	if !strings.Contains(f.Scripts()[2], "repeat with s in terminals of t") {
		t.Errorf("list script = %s", f.Scripts()[2])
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

// covers: GHOSTTY-FOCUS-001
func TestFocusMirrored(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	withFocus := func(active, focused string) string {
		return fmt.Sprintf(`{"session_id":"session:1","active_window_id":%q,"windows":[`+
			`{"window_id":"w1","focused_block_id":%q,"layers":[{"kind":"tiled","layout":%s}]},`+
			`{"window_id":"w2","focused_block_id":"c","layers":[{"kind":"tiled","layout":%s}]}]}`,
			active, focused, split("horizontal", leaf("a"), leaf("b")), leaf("c"))
	}
	sync := func(v string) string { // without the listing every Sync does
		return strings.TrimPrefix(strings.ReplaceAll(","+doSync(t, f, b, v), ",list", ""), ",")
	}
	doSync(t, f, b, withFocus("w1", "b"))
	ta, _ := b.Terminal("a")
	// Focus moves within the active window: only a focus command.
	got := sync(withFocus("w1", "a"))
	if got != "focus "+ta {
		t.Errorf("focus change issued %q, want focus %s", got, ta)
	}
	// Nothing changed: nothing issued.
	if got := sync(withFocus("w1", "a")); got != "" {
		t.Errorf("unchanged view issued %q", got)
	}
	// Another window becomes active: its tab is selected and its block focused.
	got = sync(withFocus("w2", "a"))
	if got != "select T2" {
		t.Errorf("switching to a one-pane window issued %q, want only select T2", got)
	}
	// Back to the split window: its tab is selected and its focused block focused.
	got = sync(withFocus("w1", "b"))
	tb, _ := b.Terminal("b")
	if got != "select T1,focus "+tb {
		t.Errorf("switching back issued %q, want select T1,focus %s", got, tb)
	}
}

// A focused block without a Ghostty surface (closed there by the user)
// does not make every later Sync list Ghostty again.
func TestFocusWithoutSurfaceIsQuiet(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	view := func(focused string) string {
		return fmt.Sprintf(`{"session_id":"session:1","active_window_id":"w1","windows":[`+
			`{"window_id":"w1","focused_block_id":%q,"layers":[{"kind":"tiled","layout":%s}]}]}`,
			focused, split("horizontal", leaf("a"), leaf("b")))
	}
	doSync(t, f, b, view("a"))
	delete(b.terms, "b") // as if its surface was closed in Ghostty
	for i := 0; i < 3; i++ {
		if got := doSync(t, f, b, view("b")); got != "" {
			t.Fatalf("sync %d issued %q, want nothing", i, got)
		}
	}
}

// covers: GHOSTTY-MIRROR-003
func TestMirrorRebuildsRearrangedTab(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, oneWindow(split("horizontal", leaf("a"), split("vertical", leaf("b"), leaf("c")))))
	// a and b swap places: the same blocks, arranged differently.
	got := doSync(t, f, b, oneWindow(split("horizontal", leaf("b"), split("vertical", leaf("a"), leaf("c")))))
	if !strings.HasPrefix(got, "list,tab W1,") || !strings.HasSuffix(got, ",close T1") {
		t.Fatalf("swap: commands = %s, want a rebuilt tab", got)
	}
	if tab, _ := b.Tab("w"); tab != "T2" {
		t.Errorf("tab = %s, want T2", tab)
	}
	// c moves beside b within the window: rebuilt again.
	got = doSync(t, f, b, oneWindow(split("horizontal", split("horizontal", leaf("c"), leaf("b")), leaf("a"))))
	if !strings.HasSuffix(got, ",close T2") {
		t.Fatalf("move: commands = %s, want a rebuilt tab", got)
	}
	// A block closes and a new one splits a shown block: the shown blocks
	// keep their arrangement, so the tab grows instead.
	got = doSync(t, f, b, oneWindow(split("horizontal", leaf("c"), split("vertical", leaf("a"), leaf("n")))))
	if strings.Contains(got, "tab") || !strings.Contains(got, "split") {
		t.Fatalf("close and split: commands = %s, want a split only", got)
	}
}

// covers: GHOSTTY-MIRROR-003
func TestMirrorMoveAcrossWindows(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, windows("w1", "w1", split("horizontal", leaf("a"), leaf("b")), "w2", leaf("d")))
	termB, _ := b.Terminal("b")
	// b moves below d: w1 loses a running block, w2 gains one it never
	// showed. w1 is rebuilt (its old tab, with b's surface, closes) and w2
	// grows a surface for b.
	got := doSync(t, f, b, windows("w1", "w1", leaf("a"), "w2", split("vertical", leaf("d"), leaf("b"))))
	if !strings.Contains(got, "close T1") || !strings.Contains(got, "split S3 down") {
		t.Fatalf("commands = %s", got)
	}
	if t2, _ := b.Terminal("b"); t2 == termB || t2 == "" {
		t.Errorf("b still on %q (was %s)", t2, termB)
	}
	// Swapping a and d across the two windows rebuilds both.
	got = doSync(t, f, b, windows("w1", "w1", leaf("d"), "w2", split("vertical", leaf("a"), leaf("b"))))
	if strings.Count(got, "close ") != 2 {
		t.Fatalf("swap across windows: commands = %s, want two tabs closed", got)
	}
	for _, blk := range []string{"a", "b", "d"} {
		if _, ok := b.Terminal(blk); !ok {
			t.Errorf("%s has no terminal", blk)
		}
	}
}

// covers: GHOSTTY-CLOSE-002
func TestWindowTransferredAway(t *testing.T) {
	f := &Fake{}
	b := newBridge(f)
	doSync(t, f, b, windows("w1", "w1", leaf("a"), "w2", leaf("b")))
	// w2 moves to another session: its block keeps running, so only the
	// bridge can close its tab.
	if got := doSync(t, f, b, windows("w1", "w1", leaf("a"))); got != "list,close T2" {
		t.Fatalf("commands = %s, want list,close T2", got)
	}
	if _, ok := b.Tab("w2"); ok {
		t.Error("tab of w2 is still known")
	}
	wantTerms(t, b, map[string]string{"a": "S1", "b": ""})
	// The last window moves away while a new one arrives: the Ghostty
	// window closed with its last tab, so the new one opens a window.
	got := doSync(t, f, b, windows("w3", "w3", leaf("c")))
	if want := "list,close T1,window,select T3"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	// Unchanged views do nothing.
	if got := doSync(t, f, b, windows("w3", "w3", leaf("c"))); got != "" {
		t.Fatalf("unchanged view ran %s", got)
	}
}
