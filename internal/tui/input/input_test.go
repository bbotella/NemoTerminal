// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package input

import (
	"bytes"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
)

func matcher(bs ...keymatch.Binding) *keymatch.Matcher {
	return keymatch.New(keymatch.Keymap{Bindings: bs}, func(string) bool { return true })
}

func bind(action string, keys ...string) keymatch.Binding {
	return keymatch.Binding{Keys: keys, Action: action}
}

func kinds(evs []Event) []Kind {
	var out []Kind
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

// covers: TUI-KEY-001
func TestKeys(t *testing.T) {
	r := New(matcher(bind("ui.palette", "ctrl+shift+p"), bind("ui.split_right", "cmd+d")))
	// Plain typing goes to the pane as typed.
	evs := r.Feed([]byte("ls\r"))
	if len(evs) != 3 || evs[0].Kind != Key || string(evs[0].PaneBytes()) != "l" || string(evs[2].PaneBytes()) != "\r" {
		t.Fatalf("plain keys: %+v", evs)
	}
	// Bound keys, as the kitty protocol reports them.
	evs = r.Feed([]byte("\x1b[112;6u\x1b[100;9u"))
	if len(evs) != 2 || evs[0].Kind != Perform || evs[0].Result.Binding.Action != "ui.palette" || evs[1].Result.Binding.Action != "ui.split_right" {
		t.Fatalf("bound keys: %+v", evs)
	}
	// An unbound key the kitty protocol reported reaches the pane as a
	// terminal without it sends it.
	evs = r.Feed([]byte("\x1b[97;5u"))
	if len(evs) != 1 || evs[0].Kind != Key || !bytes.Equal(evs[0].PaneBytes(), []byte{1}) {
		t.Fatalf("ctrl+a: %+v %q", evs, evs[0].PaneBytes())
	}
	// Legacy keys stay as they came.
	evs = r.Feed([]byte("\x1b[A"))
	if len(evs) != 1 || string(evs[0].PaneBytes()) != "\x1b[A" {
		t.Fatalf("arrow: %+v", evs)
	}
}

// covers: TUI-KEY-001
func TestSequence(t *testing.T) {
	r := New(matcher(bind("ui.rename_tab", "ctrl+shift+r", "t")))
	evs := r.Feed([]byte("\x1b[114;6u"))
	if len(evs) != 1 || !evs[0].Used() {
		t.Fatalf("first key of a sequence: %+v", evs)
	}
	evs = r.Feed([]byte("t"))
	if len(evs) != 1 || evs[0].Kind != Perform || evs[0].Used() || evs[0].Result.Binding.Action != "ui.rename_tab" {
		t.Fatalf("second key: %+v", evs)
	}
}

// covers: TUI-KEY-001
func TestPaste(t *testing.T) {
	r := New(matcher(bind("ui.palette", "p")))
	// A paste split across reads comes out whole, and the bound key inside
	// it is text.
	var evs []Event
	evs = append(evs, r.Feed([]byte("\x1b[200~pa"))...)
	evs = append(evs, r.Feed([]byte("ste\x1b[2"))...)
	evs = append(evs, r.Feed([]byte("01~x"))...)
	if len(evs) != 2 || evs[0].Kind != Paste || string(evs[0].Text) != "paste" || evs[1].Kind != Key {
		t.Fatalf("paste: %+v", evs)
	}
	if got := PasteBytes([]byte("a\x1b[201~b"), true); string(got) != "\x1b[200~a[201~b\x1b[201~" {
		t.Errorf("bracketed paste %q", got)
	}
	if got := PasteBytes([]byte("a\x1b[200~b"), false); string(got) != "a[200~b" {
		t.Errorf("plain paste %q", got)
	}
}

// covers: TUI-KEY-001 TUI-MOUSE-001
func TestReports(t *testing.T) {
	r := New(nil)
	evs := r.Feed([]byte("\x1b[<0;5;3M\x1b[?1u\x1b[?2026;2$y"))
	if len(evs) != 3 || evs[0].Kind != Mouse || evs[0].Mouse.X != 4 || evs[0].Mouse.Y != 2 {
		t.Fatalf("reports: %+v", evs)
	}
	if evs[1].Kind != Report || !KittyReply(evs[1].Raw) {
		t.Errorf("kitty reply: %+v", evs[1])
	}
	if ok, sup := SyncReply(evs[2].Raw); evs[2].Kind != Report || !ok || !sup {
		t.Errorf("sync reply: %+v", evs[2])
	}
	if ok, sup := SyncReply([]byte("\x1b[?2026;0$y")); !ok || sup {
		t.Error("an unknown mode counted as supported")
	}
}

// covers: TUI-KEY-001
func TestEscape(t *testing.T) {
	r := New(matcher(bind("ui.close", "escape")))
	if evs := r.Feed([]byte{0x1b}); len(evs) != 0 || !r.Pending() {
		t.Fatalf("a lone ESC did not wait: %+v", evs)
	}
	evs := r.Flush()
	if len(evs) != 1 || evs[0].Kind != Perform || evs[0].Result.Binding.Action != "ui.close" {
		t.Fatalf("flushed ESC: %+v", evs)
	}
}

// covers: TUI-KEY-001
func TestPasteCannotEndItself(t *testing.T) {
	// Taking out the inner marker joins the outer pieces into a new one.
	text := []byte("a\x1b[20\x1b[201~1~b\x1b[2\x1b[200~00~c")
	got := PasteBytes(text, true)
	inner := got[len(pasteStart) : len(got)-len(pasteEnd)]
	if bytes.IndexByte(inner, 0x1b) >= 0 || string(inner) != "a[20[201~1~b[2[200~00~c" {
		t.Errorf("the paste holds %q", inner)
	}
	if got := PasteBytes([]byte("plain\x1b[Atext"), false); string(got) != "plain[Atext" {
		t.Errorf("unbracketed: %q", got)
	}
	// It takes time in proportion to the text: deeply nested pieces, 1 MiB.
	n := 1 << 20 / 12
	nested := append(append(bytes.Repeat([]byte("\x1b[20"), n), pasteEnd...), bytes.Repeat([]byte("1~"), n)...)
	start := time.Now()
	out := PasteBytes(nested, true)
	if d := time.Since(start); d > time.Second {
		t.Errorf("1 MiB took %v", d)
	}
	if bytes.IndexByte(out[len(pasteStart):len(out)-len(pasteEnd)], 0x1b) >= 0 {
		t.Error("an ESC is left")
	}
}

// covers: TUI-KEY-001
func TestPasteWithoutEnd(t *testing.T) {
	r := New(matcher(bind("ui.palette", "p")))
	evs := r.Feed([]byte("\x1b[200~lost"))
	if len(evs) != 0 || !r.Pasting() {
		t.Fatalf("open paste: %+v", evs)
	}
	// A stall passes on what came, and the paste stays open.
	if evs := r.FlushPaste(); len(evs) != 1 || string(evs[0].Text) != "lost" || !r.Pasting() {
		t.Fatalf("flushed: %+v", evs)
	}
	r.Feed([]byte(" end"))
	evs = r.EndPaste()
	if len(evs) != 1 || evs[0].Kind != Paste || string(evs[0].Text) != " end" || r.Pasting() {
		t.Fatalf("ended paste: %+v", evs)
	}
	// Keys work again after it.
	if evs := r.Feed([]byte("p")); len(evs) != 1 || evs[0].Kind != Perform {
		t.Errorf("after the paste: %+v", evs)
	}
	// A huge paste comes out in parts.
	r.Feed([]byte("\x1b[200~"))
	big := bytes.Repeat([]byte("x"), MaxPaste+10)
	evs = r.Feed(big)
	evs = append(evs, r.Feed([]byte("\x1b[201~"))...)
	total := 0
	for _, e := range evs {
		if e.Kind != Paste || len(e.Text) > MaxPaste {
			t.Fatalf("part %+v", e.Kind)
		}
		total += len(e.Text)
	}
	if len(evs) < 2 || total != len(big) {
		t.Errorf("%d parts, %d bytes, want %d", len(evs), total, len(big))
	}
	// And so does one whose end comes in the same read.
	evs = r.Feed(append(append([]byte("\x1b[200~"), big...), "\x1b[201~"...))
	total = 0
	for _, e := range evs {
		if e.Kind != Paste || len(e.Text) > MaxPaste {
			t.Fatalf("part %v of %d bytes", e.Kind, len(e.Text))
		}
		total += len(e.Text)
	}
	if total != len(big) {
		t.Errorf("%d bytes, want %d", total, len(big))
	}
}
