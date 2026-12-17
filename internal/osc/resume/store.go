// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"io/fs"
	"slices"
	"sort"
	"sync"
)

// RecordFileMode is the only mode a file holding records may be created
// with (OSC7577-SEC-002).
const RecordFileMode fs.FileMode = 0o600

// maxTracked bounds the per-pid last-accepted-time table (OSC7577-TIME-002).
const maxTracked = 4096

// Record is an accepted resume command.
type Record struct {
	Pid  int
	Time int64
	Argv []string
	// Cwd is the reported working directory, or "" if none was reported.
	Cwd string
	// UID is the user that accepted the report (OSC7577-RESTORE-004).
	UID int
	// InFlight marks a resume attempt in progress (OSC7577-RESTORE-005).
	InFlight bool
}

func (r Record) clone() Record {
	r.Argv = slices.Clone(r.Argv)
	return r
}

// StoreConfig configures a Store.
type StoreConfig struct {
	// UID is the uid nemo runs as.
	UID int
	// AllowRoot is the explicit opt-in that lets a uid-0 store accept
	// reports (OSC7577-RECORD-009).
	AllowRoot bool
}

// Store holds the records of one pane, keyed by owner pid. It is safe for
// concurrent use.
type Store struct {
	mu      sync.Mutex
	cfg     StoreConfig
	records map[int]Record
	last    map[int]int64 // last accepted time per pid (OSC7577-TIME-002)
}

// NewStore returns an empty store for one pane.
func NewStore(cfg StoreConfig) *Store {
	return &Store{cfg: cfg, records: map[int]Record{}, last: map[int]int64{}}
}

// Apply applies a verified report to the store and returns the final
// outcome, which may be downgraded from Verify's:
//   - a uid-0 store without opt-in ignores everything (OSC7577-RECORD-009);
//   - Ignored changes nothing (OSC7577-RECORD-001);
//   - a report earlier than the pid's last accepted one is Ignored
//     (OSC7577-TIME-002);
//   - Rejected removes the owner's records (OSC7577-RECORD-002);
//   - an argv report for a new pid in a full store is Rejected
//     (OSC7577-RECORD-005);
//   - Accepted replaces or clears the pid's record (OSC7577-RECORD-003,
//     OSC7577-RECORD-004).
func (s *Store) Apply(r Report, o Outcome) Outcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.UID == 0 && !s.cfg.AllowRoot {
		return Ignored
	}
	if o != Accepted && o != Rejected {
		return Ignored
	}
	if r.Pid <= 0 || r.Pid > MaxPID {
		// No usable owner: nothing to remove (OSC7577-RECORD-002).
		return Rejected
	}
	if t, ok := s.last[r.Pid]; ok && r.Time < t {
		return Ignored
	}
	s.prune(r.Time)
	if o == Accepted && !r.Clear {
		if _, exists := s.records[r.Pid]; !exists && len(s.records) >= MaxRecords {
			o = Rejected
		}
		if len(r.Argv) == 0 || checkProgram(r.Argv[0]) != "" {
			o = Rejected
		}
	}
	if o == Rejected {
		delete(s.records, r.Pid)
		return Rejected
	}
	s.setLast(r.Pid, r.Time)
	if r.Clear {
		delete(s.records, r.Pid)
		return Accepted
	}
	s.records[r.Pid] = Record{Pid: r.Pid, Time: r.Time, Argv: slices.Clone(r.Argv), Cwd: r.Cwd, UID: s.cfg.UID}
	return Accepted
}

// prune forgets last-accepted times so old that no report can still be
// both in the time window and earlier than them (OSC7577-TIME-002).
func (s *Store) prune(t int64) {
	limit := t - 2*int64(TimeWindow.Seconds())
	for pid, lt := range s.last {
		if lt < limit {
			delete(s.last, pid)
		}
	}
}

func (s *Store) setLast(pid int, t int64) {
	if _, ok := s.last[pid]; !ok && len(s.last) >= maxTracked {
		oldest, ot := 0, int64(0)
		for p, lt := range s.last {
			if oldest == 0 || lt < ot {
				oldest, ot = p, lt
			}
		}
		delete(s.last, oldest)
	}
	s.last[pid] = t
}

// Clear removes the records of one pid: the owner exited, a resume failed,
// or a record must be discarded (OSC7577-RECORD-007). It reports whether a
// record was removed.
func (s *Store) Clear(pid int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.records[pid]
	delete(s.records, pid)
	return ok
}

// ClearAll removes every record; used when the user closes the pane on
// purpose (OSC7577-RECORD-007).
func (s *Store) ClearAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.records)
}

// List returns copies of the records ordered by pid (OSC7577-RECORD-008).
func (s *Store) List() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, r.clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pid < out[j].Pid })
	return out
}

// Get returns a copy of one pid's record.
func (s *Store) Get(pid int) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[pid]
	return r.clone(), ok
}

// Load installs records read back from persistence. A record still marked
// in flight belongs to an attempt that never completed: it is removed, not
// resumed, so it cannot hold a slot forever (OSC7577-RESTORE-005). Invalid
// records and records beyond MaxRecords are dropped too. Load returns the
// number of records it dropped, so that the caller knows to persist the
// removal (OSC7577-RESTORE-007).
func (s *Store) Load(recs []Record) (dropped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range recs {
		if r.InFlight || r.Pid <= 0 || r.Pid > MaxPID || len(r.Argv) == 0 || checkProgram(r.Argv[0]) != "" {
			dropped++
			continue
		}
		if _, ok := s.records[r.Pid]; !ok && len(s.records) >= MaxRecords {
			dropped++
			continue
		}
		s.records[r.Pid] = r.clone()
	}
	return dropped
}

// Begin marks pid's record in flight before a resume attempt and returns a
// copy. It fails if there is no record or the record is already in flight,
// meaning an earlier attempt never completed (OSC7577-RESTORE-005).
func (s *Store) Begin(pid int) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[pid]
	if !ok || r.InFlight {
		return Record{}, false
	}
	r.InFlight = true
	s.records[pid] = r
	return r.clone(), true
}

// Finish ends a resume attempt started by Begin. On failure the record is
// removed and never retried. On success it moves to newPid, the resumed
// process, and loses its in-flight mark (OSC7577-RESTORE-005).
func (s *Store) Finish(oldPid, newPid int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, exists := s.records[oldPid]
	if !exists || !r.InFlight {
		return
	}
	delete(s.records, oldPid)
	if !ok || newPid <= 0 || newPid > MaxPID {
		return
	}
	r.Pid, r.InFlight = newPid, false
	s.records[newPid] = r
}
