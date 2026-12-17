// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package status

import (
	"slices"
	"strings"
)

// Record capacity bounds (OSC7501-LIMIT-007).
const (
	MaxRecords = 256
	MinRecords = 64
)

// QueryReplyPayload is the payload nemo answers a query with (OSC7501-QUERY-002).
const QueryReplyPayload = "?:states=idle,working,done,blocked,error:kinds=permission,question,auth"

// Record is what a terminal stores for one id (OSC7501-RECORD-001). It holds exactly
// the fields of the report that last addressed it (OSC7501-RECORD-002).
type Record struct {
	// ID is the record's id; "" is the root record.
	ID          string
	State       State // never StateClear
	Kind        Kind
	Progress    int
	HasProgress bool
	App         string // as reported; see Store.EffectiveApp for inheritance
	Title       string
	HasTitle    bool
	Msg         string
	HasMsg      bool
	// Seq is the store-local update counter of the report that set this record;
	// a larger Seq means more recently updated (OSC7501-LIMIT-008).
	Seq uint64
}

// Options configures a Store.
type Options struct {
	// MaxRecords is the record capacity. Zero means MaxRecords; other values are
	// clamped to [MinRecords, MaxRecords] (OSC7501-LIMIT-007).
	MaxRecords int
	// DropIdle drops idle records on process exit and prompt start instead of
	// keeping them, which is the default (OSC7501-LIFE-004).
	DropIdle bool
}

// Change describes the effect of applying one report (OSC7501-RECORD-008).
type Change struct {
	// Updated is true when Record was created or replaced.
	Updated bool
	Record  Record
	// Removed lists ids removed by clear, in listing order (OSC7501-RECORD-007).
	Removed []string
	// Evicted lists the id evicted to make room, if any (OSC7501-LIMIT-008).
	Evicted []string
}

// Store holds the OSC 7501 records of one terminal. It is not safe for concurrent
// use; the owning terminal serialises access. The zero value is not usable; use
// [NewStore].
type Store struct {
	max      int
	dropIdle bool
	records  map[string]Record
	seq      uint64
	seen     bool
}

// NewStore returns an empty store (OSC7501-LIMIT-007).
func NewStore(o Options) *Store {
	m := o.MaxRecords
	switch {
	case m == 0 || m > MaxRecords:
		m = MaxRecords
	case m < MinRecords:
		m = MinRecords
	}
	return &Store{max: m, dropIdle: o.DropIdle, records: make(map[string]Record)}
}

// Cap returns the store's record capacity (OSC7501-LIMIT-007).
func (s *Store) Cap() int { return s.max }

// Len returns the number of records.
func (s *Store) Len() int { return len(s.records) }

// Handle parses one payload and applies it. For a query it returns the reply
// sequence, terminated like the query (OSC7501-QUERY-001..004); reports never
// produce a reply. A parse error leaves the store untouched (OSC7501-PARSE-006).
//
// The payload is checked with [Parse], so the size cap is always the
// conservative [MaxPayload] (the cap for an ST-terminated sequence), even
// when t is BEL and the sequence could carry one more byte. LIMIT-001 allows
// this (nemo-choice); t only selects the reply's terminator.
func (s *Store) Handle(payload []byte, t Terminator) (reply []byte, ch Change, err error) {
	r, err := Parse(payload)
	if err != nil {
		return nil, Change{}, err
	}
	if r.Query {
		return QueryReply(t), Change{}, nil
	}
	ch, err = s.Apply(r)
	return nil, ch, err
}

// QueryReply returns the full feature-detection reply using terminator t
// (OSC7501-QUERY-002, OSC7501-QUERY-003). It contains nothing from any report
// (OSC7501-QUERY-004).
func QueryReply(t Terminator) []byte {
	b := make([]byte, 0, len(introducer)+len(QueryReplyPayload)+2)
	b = append(b, introducer...)
	b = append(b, QueryReplyPayload...)
	return append(b, t.String()...)
}

// Apply applies a report. It validates r first (OSC7501-PARSE-006) and changes
// nothing if r is invalid. A query is a no-op (OSC7501-QUERY-001).
//
// Covers OSC7501-RECORD-001..006, OSC7501-RECORD-008, OSC7501-LIFE-007 and OSC7501-LIMIT-008.
func (s *Store) Apply(r Report) (Change, error) {
	if err := r.Validate(); err != nil {
		return Change{}, err
	}
	if r.Query {
		return Change{}, nil
	}
	s.seen = true
	if r.State == StateClear {
		var removed []string
		if r.ID == "" {
			removed = s.removeIf(func(Record) bool { return true })
		} else {
			prefix := r.ID + "/"
			removed = s.removeIf(func(rec Record) bool {
				return rec.ID == r.ID || strings.HasPrefix(rec.ID, prefix)
			})
		}
		return Change{Removed: removed}, nil
	}
	var ch Change
	if _, exists := s.records[r.ID]; !exists && len(s.records) >= s.max {
		ch.Evicted = []string{s.evictLRU()}
	}
	s.seq++
	rec := Record{
		ID: r.ID, State: r.State, Kind: r.Kind,
		Progress: r.Progress, HasProgress: r.HasProgress,
		App: r.App, Title: r.Title, HasTitle: r.HasTitle, Msg: r.Msg, HasMsg: r.HasMsg,
		Seq: s.seq,
	}
	s.records[r.ID] = rec
	ch.Updated, ch.Record = true, rec
	return ch, nil
}

func (s *Store) evictLRU() string {
	var oldest string
	var minSeq uint64
	first := true
	for id, rec := range s.records {
		if first || rec.Seq < minSeq {
			oldest, minSeq, first = id, rec.Seq, false
		}
	}
	delete(s.records, oldest)
	return oldest
}

func (s *Store) removeIf(pred func(Record) bool) []string {
	var removed []string
	for id, rec := range s.records {
		if pred(rec) {
			removed = append(removed, id)
		}
	}
	for _, id := range removed {
		delete(s.records, id)
	}
	slices.SortFunc(removed, CompareIDs)
	return removed
}

// lifetime drops working and blocked records, and idle ones only with DropIdle
// (OSC7501-LIFE-002..004).
func (s *Store) lifetime() []string {
	return s.removeIf(func(rec Record) bool {
		switch rec.State {
		case StateWorking, StateBlocked:
			return true
		case StateIdle:
			return s.dropIdle
		}
		return false
	})
}

// ProcessExit applies the process-exit lifetime rule and returns the removed ids
// (OSC7501-LIFE-002, OSC7501-LIFE-004).
func (s *Store) ProcessExit() []string { return s.lifetime() }

// PromptStart applies the rule for a new shell prompt (OSC 133 A) and returns the
// removed ids (OSC7501-LIFE-003, OSC7501-LIFE-004).
func (s *Store) PromptStart() []string { return s.lifetime() }

// Reset handles a full reset (RIS): every record is removed and the OSC 9;4 flag is
// cleared (OSC7501-LIFE-005). It returns the removed ids.
func (s *Store) Reset() []string {
	s.seen = false
	return s.removeIf(func(Record) bool { return true })
}

// SoftReset handles DECSTR. It deliberately does nothing: records belong to the
// terminal, and soft resets and screen switches leave them alone (OSC7501-LIFE-006).
func (s *Store) SoftReset() {}

// ReportSeen reports whether a report has been applied since creation or the last
// RIS; while true, the terminal should stop mapping OSC 9;4 (OSC7501-LIFE-007).
func (s *Store) ReportSeen() bool { return s.seen }

// Get returns the record with the given id ("" for the root).
func (s *Store) Get(id string) (Record, bool) {
	rec, ok := s.records[id]
	return rec, ok
}

// List returns every record in listing order (OSC7501-RECORD-007).
func (s *Store) List() []Record {
	out := make([]Record, 0, len(s.records))
	for _, rec := range s.records {
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b Record) int { return CompareIDs(a.ID, b.ID) })
	return out
}

// EffectiveApp returns the app of the record with the given id, or, if it has none,
// that of its nearest existing ancestor that has one, the root last
// (OSC7501-RECORD-004). It returns "" when none is found. The id itself need not
// have a record.
func (s *Store) EffectiveApp(id string) string {
	for {
		if rec, ok := s.records[id]; ok && rec.App != "" {
			return rec.App
		}
		if id == "" {
			return ""
		}
		if i := strings.LastIndexByte(id, '/'); i >= 0 {
			id = id[:i]
		} else {
			id = ""
		}
	}
}

// CompareIDs orders ids depth-first, segment by segment, byte-wise; the root ""
// sorts first (OSC7501-RECORD-007).
func CompareIDs(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	for {
		as, arest, amore := strings.Cut(a, "/")
		bs, brest, bmore := strings.Cut(b, "/")
		if c := strings.Compare(as, bs); c != 0 {
			return c
		}
		switch {
		case !amore && !bmore:
			return 0
		case !amore:
			return -1
		case !bmore:
			return 1
		}
		a, b = arest, brest
	}
}
