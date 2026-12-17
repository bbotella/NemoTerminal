// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package status

import (
	"fmt"
	"strings"
	"testing"
)

var specVectors = []string{
	"state=blocked:kind=permission:app=terraform:msg=QXBwbHkgMyB0byBhZGQsIDEgdG8gY2hhbmdlLCAwIHRvIGRlc3Ryb3k/",
	"state=working:app=brew:msg=SW5zdGFsbGluZyB1cGRhdGVz",
	"state=blocked:kind=auth:app=brew:msg=UGFzc3dvcmQgcmVxdWlyZWQgdG8gaW5zdGFsbCB1cGRhdGVz",
	"state=done:app=brew:msg=VXBncmFkZWQgMTIgcGFja2FnZXM=",
	"state=working:app=deploy:msg=RGVwbG95aW5nIHYyLjQuMQ==",
	"state=working:id=us-east:title=VVMgRWFzdA==:progress=40:msg=UHVzaGluZyBpbWFnZQ==",
	"state=blocked:kind=permission:id=eu-west:title=RVUgV2VzdA==:msg=QXBwcm92ZSBkZXBsb3kgdG8gZXUtd2VzdCAocHJvZHVjdGlvbik/",
	"state=done:id=us-east:title=VVMgRWFzdA==:msg=SGVhbHRoeQ==",
	"state=clear:id=us-east",
	"state=clear:id=eu-west",
	"state=done:app=deploy:msg=RGVwbG95ZWQgdG8gMyByZWdpb25z",
	"?",
	" state = idle : app = x ",
	"state=idle:msg=SGk==",
	"state=idle:msg=wps=",
	"state=idle:id=a/b/c/d/e/f/g/h/i",
	"state=working:progress=007:kind=auth",
	"state=clear",
}

// FuzzParse checks that Parse never panics, that accepted reports obey every value rule,
// that the canonical encoding round-trips, and that both terminators frame identically.
// covers: OSC7501-PARSE-007, OSC7501-PARSE-008, OSC7501-PARSE-001
func FuzzParse(f *testing.F) {
	for _, v := range specVectors {
		f.Add([]byte(v))
	}
	f.Fuzz(func(t *testing.T, payload []byte) {
		r, err := Parse(payload)
		if err != nil {
			if r != (Report{}) {
				t.Fatalf("error %v with non-zero report %+v", err, r)
			}
		} else if verr := r.Validate(); verr != nil {
			t.Fatalf("Parse(%q) accepted invalid report %+v: %v", payload, r, verr)
		}
		if err == nil {
			canon := r.AppendPayload(nil)
			back, err := parsePayload(canon)
			if err != nil || back != r {
				t.Fatalf("round trip of %q via %q: %+v, %v", payload, canon, back, err)
			}
		}
		if len(payload) <= MaxPayload && !strings.ContainsAny(string(payload), "\x1b\x07") {
			for _, term := range []Terminator{TermST, TermBEL} {
				seq := introducer + string(payload) + term.String()
				r2, gotTerm, err2 := ParseSequence([]byte(seq))
				if r2 != r || (err == nil) != (err2 == nil) || gotTerm != term {
					t.Fatalf("ParseSequence(%q) = %+v, %v, %v; Parse = %+v, %v", seq, r2, gotTerm, err2, r, err)
				}
			}
		}
	})
}

var fuzzStates = []string{"idle", "working", "done", "blocked", "error", "clear"}

// fuzzID builds one of 1+8+64+512 ids from two bytes, so eviction is reached.
func fuzzID(a, b byte) string {
	depth := int(a % 4)
	v := int(a)>>2 | int(b)<<6
	segs := make([]string, depth)
	for i := range segs {
		segs[i] = string(rune('a' + v&7))
		v >>= 3
	}
	return strings.Join(segs, "/")
}

func synthPayload(b0, b1, b2, b3 byte) string {
	var sb strings.Builder
	sb.WriteString("state=" + fuzzStates[int(b0)%len(fuzzStates)])
	if id := fuzzID(b1, b2); id != "" {
		sb.WriteString(":id=" + id)
	}
	if b3&1 != 0 {
		sb.WriteString(":kind=" + []string{"permission", "question", "auth", "bogus"}[b3>>1&3])
	}
	if b3&8 != 0 {
		fmt.Fprintf(&sb, ":progress=%d", int(b3)%120)
	}
	if b3&16 != 0 {
		sb.WriteString(":app=" + []string{"a", "b"}[b3>>5&1])
	}
	if b3&64 != 0 {
		sb.WriteString(":msg=SGk=")
	}
	if b3&128 != 0 {
		sb.WriteString(":title=")
	}
	return sb.String()
}

func checkStore(t *testing.T, s *Store) {
	t.Helper()
	list := s.List()
	if len(list) != s.Len() || s.Len() > s.Cap() || s.Cap() > MaxRecords || s.Cap() < MinRecords {
		t.Fatalf("len %d list %d cap %d", s.Len(), len(list), s.Cap())
	}
	for i, rec := range list {
		if i > 0 && CompareIDs(list[i-1].ID, rec.ID) >= 0 {
			t.Fatalf("list out of order: %q then %q", list[i-1].ID, rec.ID)
		}
		if rec.State == StateClear {
			t.Fatalf("stored clear record %+v", rec)
		}
		r := Report{State: rec.State, ID: rec.ID, Kind: rec.Kind, Progress: rec.Progress, HasProgress: rec.HasProgress,
			App: rec.App, Title: rec.Title, HasTitle: rec.HasTitle, Msg: rec.Msg, HasMsg: rec.HasMsg}
		if err := r.Validate(); err != nil {
			t.Fatalf("stored invalid record %+v: %v", rec, err)
		}
		if got, ok := s.Get(rec.ID); !ok || got != rec {
			t.Fatalf("Get(%q) = %+v, %v", rec.ID, got, ok)
		}
	}
}

// FuzzStore drives a store with arbitrary sequences of reports, lifetime events and
// resets, and checks the store's invariants after every step.
// covers: OSC7501-LIMIT-009, OSC7501-LIMIT-007, OSC7501-LIMIT-008
func FuzzStore(f *testing.F) {
	f.Add([]byte{4, 1, 2, 3, 4, 5, 6, 7, 0, 1, 2}, false)
	f.Add([]byte{3, 9, 's', 't', 'a', 't', 'e', '=', 'd', 'o', 'n', 'e', 5, 5, 200, 201, 255}, true)
	seq := make([]byte, 0, 1200)
	for i := 0; i < 240; i++ {
		seq = append(seq, 4, byte(i%5), byte(i*7+1), byte(i*13), byte(i))
	}
	f.Add(seq, false)
	f.Fuzz(func(t *testing.T, data []byte, keepIdle bool) {
		s := NewStore(Options{MaxRecords: MinRecords, KeepIdle: keepIdle})
		next := func() byte {
			if len(data) == 0 {
				return 0
			}
			b := data[0]
			data = data[1:]
			return b
		}
		for len(data) > 0 {
			before := s.Len()
			var ch Change
			switch op := next(); op % 8 {
			case 0:
				s.ProcessExit()
			case 1:
				s.PromptStart()
			case 2:
				s.Reset()
				if s.Len() != 0 || s.ReportSeen() {
					t.Fatal("Reset left state behind")
				}
			case 3:
				n := int(next())
				if n > len(data) {
					n = len(data)
				}
				payload := data[:n]
				data = data[n:]
				reply, c, err := s.Handle(payload, TermBEL)
				if reply != nil && string(reply) != string(QueryReply(TermBEL)) {
					t.Fatalf("unexpected reply %q", reply)
				}
				if err != nil && s.Len() != before {
					t.Fatal("rejected payload changed the store")
				}
				ch = c
			default:
				p := synthPayload(next(), next(), next(), next())
				c, err := s.Apply(mustParse(t, p))
				if err != nil {
					t.Fatalf("Apply(%q): %v", p, err)
				}
				ch = c
			}
			if len(ch.Evicted) > 0 && (before != s.Cap() || len(ch.Evicted) != 1 || !ch.Updated) {
				t.Fatalf("eviction %+v with %d records before", ch, before)
			}
			if ch.Updated {
				if got, ok := s.Get(ch.Record.ID); !ok || got != ch.Record {
					t.Fatalf("updated record not stored: %+v", ch.Record)
				}
			}
			checkStore(t, s)
		}
	})
}

func mustParse(t *testing.T, p string) Report {
	t.Helper()
	r, err := Parse([]byte(p))
	if err != nil {
		t.Fatalf("Parse(%q): %v", p, err)
	}
	return r
}
