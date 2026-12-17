// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

var fuzzSeeds = []string{
	"pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt",
	"pid=74877:time=1795543200:clear=1",
	"pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==",
	"pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94",
	"pid=1:time=1795543200:argv=bnZpbQ==:need=later",
	"pid=1:time=1795543200:argv=Li9ydW4uc2g=",
	"pid=1:time=1795543200:argv=YQ,,Yg:cwd=cHJvamVjdA==",
	"pid=1:pid=2:time=1795543200:clear=1",
	"?",
}

// FuzzVerify checks that Verify never panics and that its outcomes obey the
// spec's invariants. When sign is true the input is signed first, so the
// fuzzer explores the strict parser behind the mac check.
//
// covers: OSC7577-PARSE-001, OSC7577-PARSE-003, OSC7577-PARSE-004, OSC7577-MAC-002,
// OSC7577-MAC-003, OSC7577-TIME-001, OSC7577-VALIDATE-002, OSC7577-VALIDATE-003,
// OSC7577-VALIDATE-004, OSC7577-VALIDATE-005, OSC7577-VALIDATE-007
func FuzzVerify(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add([]byte(s), true)
		f.Add([]byte(s), false)
	}
	f.Fuzz(func(t *testing.T, in []byte, sign bool) {
		body := in
		if sign {
			body = Sign(in, docToken)
		}
		r, o := Verify(body, docToken, docNow)
		switch o {
		case Ignored:
			if r.Pid != 0 || r.Argv != nil || r.Clear || r.Cwd != "" {
				t.Fatalf("ignored report carries data: %+v", r)
			}
			return
		case Rejected:
			if r.Argv != nil || r.Clear || r.Cwd != "" {
				t.Fatalf("rejected report carries data: %+v", r)
			}
		case Accepted:
		default:
			t.Fatalf("outcome %v", o)
		}
		// Authenticated: size, mac and time must all hold.
		if len(body) > MaxBodyBytes {
			t.Fatal("over-long body authenticated")
		}
		i := bytes.LastIndex(body, []byte(":mac="))
		if i < 0 || ComputeMAC(body[:i], docToken) != string(body[i+5:]) {
			t.Fatal("authenticated without a matching mac")
		}
		if d := r.Time - docTime; d < -60 || d > 60 {
			t.Fatalf("time %d outside window", r.Time)
		}
		if r.Pid < 0 || r.Pid > MaxPID {
			t.Fatalf("pid %d", r.Pid)
		}
		if o != Accepted {
			return
		}
		if r.Pid == 0 {
			t.Fatal("accepted without owner")
		}
		if r.Clear == (r.Argv != nil) {
			t.Fatal("accepted report must have exactly one of argv and clear")
		}
		if r.Clear {
			return
		}
		if len(r.Argv) == 0 || len(r.Argv) > MaxArgv || checkProgram(r.Argv[0]) != "" {
			t.Fatalf("bad argv %q", r.Argv)
		}
		for _, a := range append(append([]string{}, r.Argv...), r.Cwd) {
			if !utf8.ValidString(a) {
				t.Fatal("invalid UTF-8 accepted")
			}
			for _, c := range a {
				if c < 0x20 || c == 0x7f || (c >= 0x80 && c <= 0x9f) {
					t.Fatal("control character accepted")
				}
			}
		}
		if r.Cwd != "" && !strings.HasPrefix(r.Cwd, "/") {
			t.Fatal("relative cwd accepted")
		}
	})
}

// FuzzStore feeds a sequence of signed reports (separated by newlines) to
// one store and checks its invariants after every step.
//
// covers: OSC7577-RECORD-001, OSC7577-RECORD-002, OSC7577-RECORD-003, OSC7577-RECORD-004,
// OSC7577-RECORD-005, OSC7577-TIME-002
func FuzzStore(f *testing.F) {
	f.Add([]byte(strings.Join(fuzzSeeds, "\n")), uint8(0))
	f.Add([]byte(fuzzSeeds[0]+"\n"+fuzzSeeds[5]+"\n"+fuzzSeeds[1]), uint8(3))
	f.Fuzz(func(t *testing.T, in []byte, mask uint8) {
		s := NewStore(StoreConfig{UID: testUID})
		for n, line := range bytes.Split(in, []byte("\n")) {
			body := line
			if mask&(1<<(n%8)) == 0 {
				body = Sign(line, docToken)
			}
			before := s.List()
			lastBefore := map[int]int64{}
			for k, v := range s.last {
				lastBefore[k] = v
			}
			r, o := Verify(body, docToken, docNow)
			got := s.Apply(r, o)
			after := s.List()

			if o == Ignored && got != Ignored {
				t.Fatal("Apply upgraded an ignored report")
			}
			if o == Rejected && got == Accepted {
				t.Fatal("Apply upgraded a rejected report")
			}
			if len(after) > MaxRecords {
				t.Fatalf("%d records", len(after))
			}
			for _, rec := range after {
				if rec.Pid <= 0 || len(rec.Argv) == 0 || checkProgram(rec.Argv[0]) != "" || rec.UID != testUID {
					t.Fatalf("invalid record %+v", rec)
				}
			}
			switch got {
			case Ignored:
				if !equalRecords(before, after) {
					t.Fatal("ignored report changed records")
				}
			case Rejected:
				if r.Pid != 0 {
					if _, ok := s.Get(r.Pid); ok {
						t.Fatal("rejected owner still has a record")
					}
				} else if !equalRecords(before, after) {
					t.Fatal("ownerless rejection changed records")
				}
				for _, rec := range after {
					if rec.Pid == r.Pid {
						continue
					}
					if !containsRecord(before, rec) {
						t.Fatal("rejection changed another pid")
					}
				}
			case Accepted:
				if t0, ok := lastBefore[r.Pid]; ok && r.Time < t0 {
					t.Fatal("earlier report accepted")
				}
				rec, ok := s.Get(r.Pid)
				if r.Clear && ok {
					t.Fatal("clear left a record")
				}
				if !r.Clear && (!ok || strings.Join(rec.Argv, "\x00") != strings.Join(r.Argv, "\x00") || rec.Cwd != r.Cwd) {
					t.Fatal("accepted record not stored")
				}
			}
		}
	})
}

func containsRecord(list []Record, r Record) bool {
	for _, x := range list {
		if x.Pid == r.Pid && x.Time == r.Time && x.Cwd == r.Cwd && strings.Join(x.Argv, "\x00") == strings.Join(r.Argv, "\x00") {
			return true
		}
	}
	return false
}

func equalRecords(a, b []Record) bool {
	if len(a) != len(b) {
		return false
	}
	for _, r := range a {
		if !containsRecord(b, r) {
			return false
		}
	}
	return true
}
