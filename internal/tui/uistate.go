// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/internal/tui/pane"
	"github.com/bbotella/NemoTerminal/internal/tui/state"
)

// saveDelay gathers changes that come close together into one write.
var saveDelay = 200 * time.Millisecond

// restoreState puts the saved view state back (TUI-STATE-002): the
// sidebar, the palette's history, the copy buffer, and scroll mode once
// the keymap is in.
func (u *UI) restoreState() {
	s := u.o.State
	if s == nil {
		return
	}
	if s.Sidebar != nil && u.sidebar {
		u.sidebar = *s.Sidebar
	}
	u.recent = slices.Clone(s.Recent)
	if u.cfg.Settings.SaveClip {
		u.clip = s.Clip
	}
	if s.Scroll != nil && s.Session == u.o.SessionID {
		sc := *s.Scroll
		u.resumeScroll = &sc
	}
}

// resumeScrollMode enters scroll mode where it was, when that pane still
// has the focus. It runs once the keymap is in and the pane's stream is
// open, so that its history is read at the pane's size; until then it
// waits, and runs again when the pane changes.
func (u *UI) resumeScrollMode() {
	r := u.resumeScroll
	if r == nil || u.router.Matcher() == nil {
		return
	}
	if u.st.View == nil {
		return // no panes yet
	}
	if p := u.panes[r.Pane]; p != nil && u.focused() == r.Pane {
		if st, _, _ := p.State(); st == pane.Opening {
			return
		}
	}
	u.resumeScroll = nil
	if u.focused() != r.Pane || u.panes[r.Pane] == nil {
		return
	}
	u.enterScroll(func() {
		s := u.scroll
		if s == nil || s.pane != r.Pane {
			return
		}
		last := max(s.lines-1, 0)
		s.top = min(max(r.Top, 0), max(s.lines-s.rows, 0))
		s.cur = pos{line: min(max(r.Line, 0), last), col: max(r.Col, 0)}
		s.query, s.back = r.Query, r.Back
		s.dirty = true
		u.dirty()
	})
}

// stateNow is the state to save, as the UI is now.
func (u *UI) stateNow() state.File {
	f := state.File{Server: u.o.State.Server, Session: u.o.SessionID, Token: u.saved.Token,
		Plugins: u.pluginSaved()}
	if c := u.st.Conn; c != nil {
		f.Token = c.Welcome.Client.ReconnectToken
	}
	if u.exiting {
		// A clean end: nothing for the next UI to take back.
		f.Token = ""
	} else {
		f.PID = os.Getpid()
	}
	side := u.sidebar
	f.Sidebar = &side
	f.Recent = u.recent
	if u.cfg.Settings.SaveClip {
		f.Clip = u.clip
	}
	if s := u.scroll; s != nil && s.eng != nil {
		f.Scroll = &state.Scroll{Pane: s.pane, Top: s.top, Line: s.cur.line, Col: s.cur.col, Query: s.query, Back: s.back}
	} else if u.resumeScroll != nil {
		f.Scroll = u.resumeScroll // not taken back yet: keep it
	}
	return f
}

func sameState(a, b state.File) bool {
	return a.Session == b.Session && a.Token == b.Token && a.PID == b.PID && a.Clip == b.Clip &&
		slices.Equal(a.Recent, b.Recent) && sameBool(a.Sidebar, b.Sidebar) && sameScroll(a.Scroll, b.Scroll) &&
		maps.EqualFunc(a.Plugins, b.Plugins, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) })
}

func sameBool(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func sameScroll(a, b *state.Scroll) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// noteState hands the saver the state when it changed since it was last
// handed over. It runs after each message the loop handles.
func (u *UI) noteState() {
	if u.o.StatePath == "" {
		return
	}
	f := u.stateNow()
	if sameState(f, u.saved) {
		return
	}
	f.Recent = slices.Clone(f.Recent)
	u.saved = f
	select {
	case <-u.saves:
	default:
	}
	u.saves <- f
}

// runSaves writes the state as it is handed over, the latest of any
// that came within saveDelay, until saves is closed; then it writes the
// last one it holds and closes done.
func (u *UI) runSaves(saves <-chan state.File, done chan<- struct{}) {
	defer close(done)
	path := u.o.StatePath
	for f := range saves {
		t := time.NewTimer(saveDelay)
	gather:
		for {
			select {
			case g, ok := <-saves:
				if !ok {
					break gather
				}
				f = g
			case <-t.C:
				break gather
			}
		}
		t.Stop()
		// A failed write leaves the last good file; the next change tries
		// again. The state is a convenience, never a reason to stop.
		_ = state.Save(path, f)
	}
}
