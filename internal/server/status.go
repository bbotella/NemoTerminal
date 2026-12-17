// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osc/status"
)

// Program status integration (feature 011): OSC 7501 reports written by a
// block's program feed its status store and become block events.

// statusMeta is what the server adds to a stored record.
type statusMeta struct {
	updated time.Time
	owner   any // {pid, name} or nil
}

type statusState struct {
	store *status.Store
	meta  map[string]statusMeta
}

// timeFormat is how event times are written (as the reference does).
const timeFormat = "2006-01-02T15:04:05.999999Z07:00"

// statusHandlers returns the VT's OSC handlers for a block: 7501 itself and
// OSC 133 A (prompt start), which ends working records (STATUS-WIRE-001).
// They run inside vt.Write with t.outMu held, so they only queue work; the
// read loop runs it after releasing the lock.
func (t *termBlock) statusHandlers() map[int]func([]byte) {
	return map[int]func([]byte){
		7501: func(payload []byte) {
			t.queue(func() { t.handleStatus(payload) })
		},
		133: func(payload []byte) {
			if bytes.HasPrefix(payload, []byte("A")) {
				t.queue(func() {
					t.statusMu.Lock()
					ids := t.st().store.PromptStart()
					t.forget(ids)
					t.statusMu.Unlock()
					t.emitRemoved(ids, "prompt")
				})
			}
		},
	}
}

func (t *termBlock) queue(f func()) { t.pending = append(t.pending, f) }

// runPending runs work queued by OSC handlers. Called by the read loop
// after it releases t.outMu.
func (t *termBlock) runPending() {
	t.outMu.Lock()
	work := t.pending
	t.pending = nil
	t.outMu.Unlock()
	for _, f := range work {
		f()
	}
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

func (t *termBlock) handleStatus(payload []byte) {
	owner := t.ownerInfo()
	t.statusMu.Lock()
	s := t.st()
	reply, ch, err := s.store.Handle(payload, status.TermST)
	if err != nil {
		t.statusMu.Unlock()
		return // invalid reports are ignored (OSC7501-PARSE-*)
	}
	if reply != nil {
		t.statusMu.Unlock()
		_, _ = t.write(reply) // queries produce no event
		return
	}
	var rec any
	id := ch.Record.ID
	if ch.Updated {
		s.meta[id] = statusMeta{updated: time.Now(), owner: owner}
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
	p := procInfo(fg, "")
	return o("pid", p.PID, "name", p.Name)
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
