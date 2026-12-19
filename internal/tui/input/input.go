// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package input splits what the outer terminal sends into keys, pastes,
// mouse reports and other reports, and matches keys against the keymap
// (TUI-KEY-001). It decides nothing about panes: the UI gets events and
// acts on them.
package input

import (
	"bytes"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/keymatch"
)

// EscDelay is how long a lone ESC waits for the rest of a sequence before
// it counts as the Escape key.
const EscDelay = 30 * time.Millisecond

// PasteDelay is how long a bracketed paste may go without input before
// what it gathered is passed on (FlushPaste), the paste staying open; and
// PasteGiveUp how long before it is taken as ended, its end marker lost
// (EndPaste), and what follows read as keys again.
const (
	PasteDelay  = 2 * time.Second
	PasteGiveUp = 15 * time.Second
)

// MaxPaste is the most a Paste event holds; a longer paste comes as
// several, which a program sees as several pastes.
const MaxPaste = 8 << 20

// Kind says what an Event is.
type Kind int

const (
	// Key: a key no binding took; send PaneBytes to the focused pane.
	Key Kind = iota
	// Perform: a binding matched; run Result's action.
	Perform
	// Paste: a whole bracketed paste, Text without its markers. Never
	// matched against bindings.
	Paste
	// Mouse: an SGR mouse report.
	Mouse
	// Report: anything else the terminal sent (replies to queries, focus
	// and legacy mouse reports), as Raw.
	Report
)

// Event is one thing that came in.
type Event struct {
	Kind   Kind
	Key    keyenc.Key
	Raw    []byte // the bytes as they came
	Text   []byte // Paste
	Mouse  keyenc.Mouse
	Result keymatch.Result
}

// Router turns input into events. It is not safe for concurrent use.
type Router struct {
	dec     keyenc.Decoder
	m       *keymatch.Matcher
	off     bool // keys are not matched (a prompt has them)
	pasting bool
	paste   bytes.Buffer
}

// New makes a router matching against m (nil: no bindings).
func New(m *keymatch.Matcher) *Router { return &Router{m: m} }

// SetMatcher replaces the keymap, keeping the active modes it still has.
func (r *Router) SetMatcher(m *keymatch.Matcher) {
	if r.m != nil && m != nil {
		m.KeepModes(r.m)
	}
	r.m = m
}

// SetMatching turns matching keys against the keymap on or off; while it
// is off every key comes out as a Key event.
func (r *Router) SetMatching(on bool) { r.off = !on }

// Matcher is the current matcher, or nil.
func (r *Router) Matcher() *keymatch.Matcher { return r.m }

// Feed takes bytes from the outer terminal and returns the events they
// complete. When Pending reports true afterwards, call Flush after
// EscDelay unless more bytes come.
func (r *Router) Feed(b []byte) []Event { return r.events(r.dec.Feed(b)) }

// Pending reports whether bytes wait for the rest of a sequence.
func (r *Router) Pending() bool { return r.dec.Pending() }

// Flush takes what is pending as it stands: a lone ESC is the Escape key.
func (r *Router) Flush() []Event { return r.events(r.dec.Flush()) }

// Pasting reports whether a bracketed paste is open.
func (r *Router) Pasting() bool { return r.pasting || r.dec.InPaste() }

// FlushPaste passes on what an open paste has gathered so far, as a
// Paste, and keeps the paste open: for a paste that stalled.
func (r *Router) FlushPaste() []Event {
	if !r.pasting || r.paste.Len() == 0 {
		return nil
	}
	out := []Event{{Kind: Paste, Text: append([]byte(nil), r.paste.Bytes()...)}}
	r.paste.Reset()
	return out
}

// EndPaste ends an open paste whose end marker never came: what was
// gathered comes out as a Paste, and what follows is read as keys.
func (r *Router) EndPaste() []Event {
	out := r.events(r.dec.EndPaste())
	if r.pasting {
		r.pasting = false
		out = append(out, Event{Kind: Paste, Text: append([]byte(nil), r.paste.Bytes()...)})
		r.paste.Reset()
	}
	return out
}

var (
	pasteStart = []byte("\x1b[200~")
	pasteEnd   = []byte("\x1b[201~")
)

func (r *Router) events(toks []keyenc.Token) []Event {
	var out []Event
	for _, t := range toks {
		switch t.Kind {
		case keyenc.TokPaste:
			raw := t.Raw
			if !r.pasting {
				raw = bytes.TrimPrefix(raw, pasteStart)
				r.pasting = true
				r.paste.Reset()
			}
			if bytes.HasSuffix(raw, pasteEnd) {
				r.paste.Write(bytes.TrimSuffix(raw, pasteEnd))
				r.pasting = false
				for r.paste.Len() > MaxPaste {
					out = append(out, Event{Kind: Paste, Text: append([]byte(nil), r.paste.Next(MaxPaste)...)})
				}
				out = append(out, Event{Kind: Paste, Text: append([]byte(nil), r.paste.Bytes()...)})
				r.paste.Reset()
				continue
			}
			r.paste.Write(raw)
			for r.paste.Len() >= MaxPaste {
				out = append(out, Event{Kind: Paste, Text: append([]byte(nil), r.paste.Next(MaxPaste)...)})
			}
		case keyenc.TokMouse:
			out = append(out, Event{Kind: Mouse, Mouse: t.Mouse, Raw: t.Raw})
		case keyenc.TokKey:
			out = append(out, r.key(t))
		default:
			out = append(out, Event{Kind: Report, Raw: t.Raw})
		}
	}
	return out
}

func (r *Router) key(t keyenc.Token) Event {
	e := Event{Kind: Key, Key: t.Key, Raw: t.Raw}
	if r.m == nil || r.off || t.Key.Action == "release" {
		return e
	}
	res := r.m.Key(t.Key)
	switch res.Kind {
	case keymatch.Perform:
		e.Kind, e.Result = Perform, res
	case keymatch.Consumed:
		e.Kind, e.Result = Perform, res // nothing to run; the key is used up
	}
	return e
}

// Used reports whether e is a key the keymap used up without an action
// to run (a sequence goes on, a mode changed).
func (e Event) Used() bool { return e.Kind == Perform && e.Result.Kind == keymatch.Consumed }

// PaneBytes are the bytes a Key event sends to a pane. Keys the outer
// terminal reported in the kitty keyboard protocol, which the UI asked
// for, are encoded again as a terminal without it would send them, since
// the program in the pane did not ask for that protocol.
func (e Event) PaneBytes() []byte {
	if kitty(e.Raw) {
		return keyenc.Encode(e.Key)
	}
	return e.Raw
}

// kitty reports whether raw is a key in the kitty keyboard protocol's own
// form: CSI ... u, or a legacy CSI key carrying an event type.
func kitty(raw []byte) bool {
	if len(raw) < 3 || raw[0] != 0x1b || raw[1] != '[' {
		return false
	}
	last := raw[len(raw)-1]
	return last == 'u' || bytes.IndexByte(raw, ':') >= 0
}

// PasteBytes returns the bytes for a paste into a pane: wrapped in bracketed
// paste markers when the program asked for them, and without any ESC, so
// that pasted text can neither end the paste early nor send an escape
// sequence of its own. Removing whole markers would not do: the bytes
// around a removed marker can join into a new one. C1 controls written as
// UTF-8 (U+009B and the like) are kept: programs reading UTF-8 do not act
// on them.
func PasteBytes(text []byte, bracketed bool) []byte {
	out := make([]byte, 0, len(text)+len(pasteStart)+len(pasteEnd))
	if bracketed {
		out = append(out, pasteStart...)
	}
	for len(text) > 0 {
		i := bytes.IndexByte(text, 0x1b)
		if i < 0 {
			out = append(out, text...)
			break
		}
		out = append(out, text[:i]...)
		text = text[i+1:]
	}
	if bracketed {
		out = append(out, pasteEnd...)
	}
	return out
}

// Terminal modes the UI sets on the outer terminal.
const (
	// KittyPush asks for the kitty keyboard protocol's first level
	// (disambiguated keys), which reports super and ctrl+shift
	// combinations; KittyPop undoes it.
	KittyPush = "\x1b[>1u"
	KittyPop  = "\x1b[<u"
	// KittyQuery asks whether the protocol is there; the answer is
	// CSI ? FLAGS u.
	KittyQuery = "\x1b[?u"
	// MouseOn turns on button, drag and SGR mouse reports; MouseOff
	// turns them off.
	MouseOn  = "\x1b[?1002h\x1b[?1006h"
	MouseOff = "\x1b[?1002l\x1b[?1006l"
	// PasteOn and PasteOff: bracketed paste.
	PasteOn  = "\x1b[?2004h"
	PasteOff = "\x1b[?2004l"
	// FocusOn and FocusOff: focus reports.
	FocusOn  = "\x1b[?1004h"
	FocusOff = "\x1b[?1004l"
	// SyncQuery asks whether synchronized output (mode 2026) is there.
	SyncQuery = "\x1b[?2026$p"
)

// KittyReply reports whether raw answers KittyQuery.
func KittyReply(raw []byte) bool {
	return len(raw) >= 4 && bytes.HasPrefix(raw, []byte("\x1b[?")) && raw[len(raw)-1] == 'u'
}

// SyncReply reports whether raw answers SyncQuery, and whether the mode
// is supported (set or reset, not unknown).
func SyncReply(raw []byte) (isReply, supported bool) {
	if !bytes.HasPrefix(raw, []byte("\x1b[?2026;")) || !bytes.HasSuffix(raw, []byte("$y")) {
		return false, false
	}
	v := raw[len("\x1b[?2026;") : len(raw)-2]
	return true, len(v) == 1 && (v[0] == '1' || v[0] == '2' || v[0] == '3' || v[0] == '4')
}
