// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osc/status"
)

// Program status integration (feature 011): OSC 7501 reports written by a
// block's program feed its status store and become block events.

// statusMeta is what the server adds to a stored record.
type statusMeta struct {
	updated time.Time
	owner   any // {pid, name} or nil
	pid     int // the owner's pid
}

type statusState struct {
	store *status.Store
	meta  map[string]statusMeta
}

// timeFormat is how event times are written (as the reference does).
const timeFormat = "2006-01-02T15:04:05.999999Z07:00"

// scanStatus watches program output for status sequences
// (STATUS-WIRE-001). It runs only on the read loop's goroutine, after the
// output was applied, so status work happens in stream order.
func (t *termBlock) scanStatus(p []byte) {
	t.scanner.scan(p, func(ev scanEvent) {
		switch {
		case ev.kind == evRIS:
			t.forgetReported() // TERM-PWD-001, TERM-TITLE-002
			t.statusDrop(func(s *status.Store) []string { return s.Reset() }, "reset")
		case bytes.HasPrefix(ev.body, []byte("7;")):
			t.onPwdReport(string(ev.body[len("7;"):])) // TERM-PWD-001
		case bytes.HasPrefix(ev.body, []byte("1337;CurrentDir=")):
			t.onPwdReport(string(ev.body[len("1337;CurrentDir="):]))
		case bytes.HasPrefix(ev.body, []byte("52;")):
			t.onClipboard(ev.body[len("52;"):]) // TERM-CLIP-001
		case bytes.HasPrefix(ev.body, []byte("7501;")):
			t.handleStatus(ev.body[len("7501;"):], ev.term)
		case bytes.HasPrefix(ev.body, []byte("7577;")):
			t.handleResume(ev.body[len("7577;"):])
		case bytes.HasPrefix(ev.body, []byte("0;")), bytes.HasPrefix(ev.body, []byte("2;")):
			// Every title set is reported, repeats and empty titles
			// included; OSC 1 (icon name) is not (TERM-TITLE-001).
			title := strings.ToValidUTF8(string(ev.body[2:]), "\uFFFD")
			p := o("title", title)
			owner := t.ownerInfo()
			if owner != nil {
				p = append(p, kv{"owner", owner})
			}
			t.onTitle(title, owner) // TERM-TITLE-002
			t.emitCoalesced("title_changed", p)
		case bytes.HasPrefix(ev.body, []byte("9;")), bytes.HasPrefix(ev.body, []byte("777;")):
			if name, p, ok := notifyEvent(strings.ToValidUTF8(string(ev.body), "\uFFFD")); ok {
				t.emitCoalesced(name, p)
			}
		case bytes.HasPrefix(ev.body, []byte("133;A")):
			t.statusDrop(func(s *status.Store) []string { return s.PromptStart() }, "prompt")
		}
	})
}

// statusDrop removes the records f returns and reports them.
func (t *termBlock) statusDrop(f func(*status.Store) []string, reason string) {
	t.statusMu.Lock()
	if t.statusDone {
		t.statusMu.Unlock()
		return
	}
	ids := f(t.st().store)
	t.forget(ids)
	t.statusMu.Unlock()
	t.emitRemoved(ids, reason)
}

func (t *termBlock) st() *statusState {
	if t.status == nil {
		t.status = &statusState{store: status.NewStore(status.Options{}), meta: map[string]statusMeta{}}
	}
	return t.status
}

func (t *termBlock) forget(ids []string) {
	for _, id := range ids {
		delete(t.st().meta, id)
	}
}

func (t *termBlock) handleStatus(payload []byte, term status.Terminator) {
	owner := t.ownerInfo()
	t.statusMu.Lock()
	if t.statusDone {
		// Reports read after the exit was handled are dropped, so no
		// unfinished record outlives the program (STATUS-EVT-002).
		t.statusMu.Unlock()
		return
	}
	s := t.st()
	reply, ch, err := s.store.Handle(payload, term)
	if err != nil {
		t.statusMu.Unlock()
		return // invalid reports are ignored (OSC7501-PARSE-*)
	}
	if reply != nil {
		t.statusMu.Unlock()
		// Queries produce no event. The reply uses the query's terminator
		// (OSC7501-QUERY-003) and never blocks the read loop: it is
		// dropped when the program's input is backed up.
		t.tryWrite(reply)
		return
	}
	var rec any
	id := ch.Record.ID
	if ch.Updated {
		m := statusMeta{updated: time.Now(), owner: owner}
		if o, ok := owner.(obj); ok && len(o) > 0 {
			m.pid, _ = o[0].v.(int)
			t.confirmOwner(id, m.updated, m.pid)
		}
		s.meta[id] = m
		rec = t.recordJSON(ch.Record)
	}
	t.forget(ch.Removed)
	t.forget(ch.Evicted)
	t.statusMu.Unlock()
	if len(ch.Evicted) > 0 {
		t.emitRemoved(ch.Evicted, "evicted")
	}
	if len(ch.Removed) > 0 {
		t.emitRemoved(ch.Removed, "report")
	}
	if rec != nil {
		t.srv.blockEvent(t.block, "program_status_changed", o("id", id, "record", rec, "reason", "report"))
	}
}

// ownerInfo is the foreground process as {pid, name}, or nil.
func (t *termBlock) ownerInfo() any {
	fg := t.foreground()
	if fg <= 0 {
		return nil
	}
	name := procName(fg) // no cwd lookup: this runs per report
	if name == "" {
		return nil // gone or exiting when it reported
	}
	return o("pid", fg, "name", name)
}

// recordJSON renders a record in the reference's field order
// (STATUS-EVT-001). Called with t.statusMu held.
func (t *termBlock) recordJSON(r status.Record) obj {
	s := t.st()
	out := o()
	if r.ID != "" {
		out = append(out, kv{"id", r.ID})
	}
	out = append(out, kv{"state", string(r.State)})
	if r.Kind != status.KindNone {
		out = append(out, kv{"kind", string(r.Kind)})
	}
	if r.HasProgress {
		out = append(out, kv{"progress", r.Progress})
	}
	if r.App != "" {
		out = append(out, kv{"app", r.App})
	}
	if app := s.store.EffectiveApp(r.ID); app != "" {
		out = append(out, kv{"effective_app", app})
	}
	if r.HasTitle {
		out = append(out, kv{"title", r.Title})
	}
	if r.HasMsg {
		out = append(out, kv{"msg", r.Msg})
	}
	m := s.meta[r.ID]
	out = append(out, kv{"updated_at", m.updated.Format(timeFormat)})
	// The owner captured at report time stays, even once it has exited.
	if m.owner != nil {
		out = append(out, kv{"owner", m.owner})
	}
	return out
}

func (t *termBlock) emitRemoved(ids []string, reason string) {
	if len(ids) == 0 {
		return
	}
	t.srv.blockEvent(t.block, "program_status_removed", o("ids", ids, "reason", reason))
}

// statusOnExit applies the process-exit rule before child_exited
// (STATUS-EVT-002).
func (t *termBlock) statusOnExit() {
	t.statusMu.Lock()
	t.statusDone = true
	ids := t.st().store.ProcessExit()
	t.forget(ids)
	t.statusMu.Unlock()
	t.emitRemoved(ids, "child_exited")
}

// statusRecords implements block.method program_status (STATUS-METHOD-001).
func (t *termBlock) statusRecords() obj {
	t.statusMu.Lock()
	defer t.statusMu.Unlock()
	recs := []any{}
	for _, r := range t.st().store.List() {
		recs = append(recs, t.recordJSON(r))
	}
	return o("records", recs)
}

// ownerConfirm is how long a reporting process must outlive its report
// to be kept as the record's owner.
const ownerConfirm = 100 * time.Millisecond

// confirmOwner drops a record's owner when its process is gone shortly
// after the report: a program that reports and exits at once leaves no
// owner, while one that exits later keeps it (STATUS-EVT-001, observed).
func (t *termBlock) confirmOwner(id string, at time.Time, pid int) {
	time.AfterFunc(ownerConfirm, func() {
		if procName(pid) != "" {
			return
		}
		t.statusMu.Lock()
		defer t.statusMu.Unlock()
		if t.status == nil {
			return
		}
		if m, ok := t.status.meta[id]; ok && m.updated.Equal(at) {
			m.owner = nil
			t.status.meta[id] = m
		}
	})
}
