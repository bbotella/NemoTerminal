// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testUID = 501

type step struct {
	body string // prefix to sign; "!" prefix means send unsigned/garbage
	now  int64  // offset from docTime
	want Outcome
}

// run applies signed reports in order and returns the final pid->argv[0] map.
func run(t *testing.T, s *Store, steps []step) {
	t.Helper()
	for i, st := range steps {
		var body []byte
		if strings.HasPrefix(st.body, "!") {
			body = []byte(st.body[1:])
		} else {
			body = signed(st.body)
		}
		r, o := Verify(body, docToken, docNow.Add(time.Duration(st.now)*time.Second))
		if got := s.Apply(r, o); got != st.want {
			t.Fatalf("step %d %q: %v (%s), want %v", i, st.body, got, r.Reason, st.want)
		}
	}
}

func pids(s *Store) map[int]string {
	m := map[int]string{}
	for _, r := range s.List() {
		m[r.Pid] = strings.Join(r.Argv, " ")
	}
	return m
}

func TestStore(t *testing.T) {
	T := strconv.Itoa(docTime)
	T1 := strconv.Itoa(docTime + 1)
	Tm1 := strconv.Itoa(docTime - 1)
	vim := ":argv=" + b64("vim")
	emacs := ":argv=" + b64("emacs")
	cases := []struct {
		name  string
		steps []step
		want  map[int]string
	}{
		// covers: OSC7577-RECORD-003
		{"accept creates", []step{{"pid=1:time=" + T + vim, 0, Accepted}}, map[int]string{1: "vim"}},
		// covers: OSC7577-RECORD-003
		{"accept replaces", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T1 + emacs, 0, Accepted}}, map[int]string{1: "emacs"}},
		// covers: OSC7577-RECORD-003
		{"separate pids", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=2:time=" + T + emacs, 0, Accepted}}, map[int]string{1: "vim", 2: "emacs"}},
		// covers: OSC7577-RECORD-004
		{"clear removes", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T + ":clear=1", 0, Accepted}}, map[int]string{}},
		// covers: OSC7577-RECORD-004
		{"clear other pid keeps", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=2:time=" + T + ":clear=1", 0, Accepted}}, map[int]string{1: "vim"}},
		// covers: OSC7577-RECORD-001, OSC7577-SEC-001
		{"ignored keeps", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"!pid=1:time=" + T + ":clear=1:mac=" + strings.Repeat("0", 64), 0, Ignored}}, map[int]string{1: "vim"}},
		// covers: OSC7577-RECORD-001, OSC7577-MAC-003
		{"oversize keeps", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T + ":clear=1:x=" + strings.Repeat("a", MaxBodyBytes), 0, Ignored}}, map[int]string{1: "vim"}},
		// covers: OSC7577-RECORD-002
		{"reject removes owner", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=2:time=" + T + emacs, 0, Accepted}, {"pid=1:time=" + T + ":argv=" + b64("./x"), 0, Rejected}}, map[int]string{2: "emacs"}},
		// covers: OSC7577-RECORD-002, OSC7577-VALIDATE-006
		{"need rejection removes", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T + vim + ":need=later", 0, Rejected}}, map[int]string{}},
		// covers: OSC7577-RECORD-002, OSC7577-VALIDATE-001
		{"reject without owner keeps", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=x1:pid=1:time=" + T + vim, 0, Rejected}, {"pid=99999999999:time=" + T + vim, 0, Rejected}}, map[int]string{1: "vim"}},
		// Observed on the reference: the first pid of a repeated pid is the owner.
		// covers: OSC7577-VALIDATE-001
		{"repeated pid removes first", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=2:time=" + T + emacs, 0, Accepted}, {"pid=1:pid=2:time=" + T + vim, 0, Rejected}}, map[int]string{2: "emacs"}},
		// covers: OSC7577-VALIDATE-001
		{"repeated pid removes first, reversed", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=2:time=" + T + emacs, 0, Accepted}, {"pid=2:pid=1:time=" + T + vim, 0, Rejected}}, map[int]string{1: "vim"}},
		// covers: OSC7577-VALIDATE-001
		{"repeated pid unusable first keeps", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=x1:pid=1:time=" + T + vim, 0, Rejected}}, map[int]string{1: "vim"}},
		// covers: OSC7577-RECORD-006, OSC7577-RECORD-002
		{"policy limit removes", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T + ":argv=" + strings.Repeat(b64("vim")+",", MaxArgv) + "eA", 0, Rejected}}, map[int]string{}},
		// covers: OSC7577-TIME-002
		{"equal time allowed", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T + ":clear=1", 0, Accepted}}, map[int]string{}},
		// covers: OSC7577-TIME-002
		{"earlier ignored", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + Tm1 + ":clear=1", 0, Ignored}}, map[int]string{1: "vim"}},
		// covers: OSC7577-TIME-002
		{"earlier rejection ignored", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + Tm1 + ":argv=" + b64("./x"), 0, Ignored}}, map[int]string{1: "vim"}},
		// covers: OSC7577-TIME-002
		{"remembered after clear", []step{{"pid=1:time=" + T1 + vim, 0, Accepted}, {"pid=1:time=" + T1 + ":clear=1", 0, Accepted}, {"pid=1:time=" + T + vim, 0, Ignored}}, map[int]string{}},
		// covers: OSC7577-TIME-002
		{"rejection does not advance", []step{{"pid=1:time=" + T1 + ":argv=" + b64("./x"), 0, Rejected}, {"pid=1:time=" + T + vim, 0, Accepted}}, map[int]string{1: "vim"}},
		// covers: OSC7577-TIME-002
		{"other pid unaffected", []step{{"pid=1:time=" + T1 + vim, 0, Accepted}, {"pid=2:time=" + T + vim, 0, Accepted}}, map[int]string{1: "vim", 2: "vim"}},
		// covers: OSC7577-SEC-001
		{"replay of same report", []step{{"pid=1:time=" + T + vim, 0, Accepted}, {"pid=1:time=" + T + vim, 30, Accepted}, {"pid=1:time=" + T + vim, 61, Ignored}}, map[int]string{1: "vim"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := NewStore(StoreConfig{UID: testUID})
			run(t, s, c.steps)
			if got := pids(s); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("records %v, want %v", got, c.want)
			}
		})
	}
}

// covers: OSC7577-RECORD-003
func TestStoreRecordFields(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	r, o := Verify([]byte("pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1"), docToken, docNow)
	if s.Apply(r, o) != Accepted {
		t.Fatal("not accepted")
	}
	got, ok := s.Get(74877)
	want := Record{Pid: 74877, Time: docTime, Argv: []string{"lazygit"}, Cwd: "/home/user/src/project", UID: testUID}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

// covers: OSC7577-RECORD-005
func TestStoreCapacity(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	T := strconv.Itoa(docTime)
	var steps []step
	for i := 1; i <= MaxRecords; i++ {
		steps = append(steps, step{fmt.Sprintf("pid=%d:time=%s:argv=%s", i, T, b64("vim")), 0, Accepted})
	}
	steps = append(steps,
		step{fmt.Sprintf("pid=%d:time=%s:argv=%s", MaxRecords+1, T, b64("vim")), 0, Rejected},
		step{fmt.Sprintf("pid=%d:time=%s:clear=1", MaxRecords+1, T), 0, Accepted},
		step{fmt.Sprintf("pid=1:time=%s:argv=%s", T, b64("emacs")), 0, Accepted},
	)
	run(t, s, steps)
	if n := len(s.List()); n != MaxRecords {
		t.Fatalf("%d records", n)
	}
	if r, _ := s.Get(1); r.Argv[0] != "emacs" {
		t.Fatal("replacement at capacity failed")
	}
}

// covers: OSC7577-RECORD-007
func TestStoreClear(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	T := strconv.Itoa(docTime)
	run(t, s, []step{{"pid=1:time=" + T + ":argv=" + b64("a"), 0, Accepted}, {"pid=2:time=" + T + ":argv=" + b64("b"), 0, Accepted}})
	if !s.Clear(1) || s.Clear(1) {
		t.Fatal("Clear(1) result")
	}
	if got := pids(s); !reflect.DeepEqual(got, map[int]string{2: "b"}) {
		t.Fatalf("after Clear: %v", got)
	}
	s.ClearAll()
	if len(s.List()) != 0 {
		t.Fatal("ClearAll left records")
	}
}

// covers: OSC7577-RECORD-008
func TestStoreListCopies(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	T := strconv.Itoa(docTime)
	run(t, s, []step{{"pid=9:time=" + T + ":argv=" + b64("z"), 0, Accepted}, {"pid=3:time=" + T + ":argv=" + b64("a"), 0, Accepted}})
	l := s.List()
	if len(l) != 2 || l[0].Pid != 3 || l[1].Pid != 9 {
		t.Fatalf("order %+v", l)
	}
	l[0].Argv[0] = "mutated"
	if r, _ := s.Get(3); r.Argv[0] != "a" {
		t.Fatal("List leaked internal slice")
	}
	g, _ := s.Get(3)
	g.Argv[0] = "mutated"
	if r, _ := s.Get(3); r.Argv[0] != "a" {
		t.Fatal("Get leaked internal slice")
	}
}

func TestStoreRoot(t *testing.T) {
	T := strconv.Itoa(docTime)
	cases := []struct {
		name  string
		cfg   StoreConfig
		want  Outcome
		count int
	}{
		// covers: OSC7577-RECORD-009
		{"root ignores", StoreConfig{UID: 0}, Ignored, 0},
		// covers: OSC7577-RECORD-009
		{"root opt-in", StoreConfig{UID: 0, AllowRoot: true}, Accepted, 1},
		// covers: OSC7577-RECORD-009
		{"user", StoreConfig{UID: testUID}, Accepted, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := NewStore(c.cfg)
			run(t, s, []step{{"pid=1:time=" + T + ":argv=" + b64("vim"), 0, c.want}})
			if len(s.List()) != c.count {
				t.Fatalf("records %d", len(s.List()))
			}
		})
	}
}

// covers: OSC7577-TIME-002
func TestStorePrune(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	s.Apply(Report{Pid: 1, Time: 1000, Argv: []string{"a"}}, Accepted)
	s.Apply(Report{Pid: 2, Time: 1000 + 121, Argv: []string{"a"}}, Accepted)
	if _, ok := s.last[1]; ok {
		t.Fatal("entry older than two windows not pruned")
	}
	s.Apply(Report{Pid: 3, Time: 1000 + 121 + 120, Argv: []string{"a"}}, Accepted)
	if _, ok := s.last[2]; !ok {
		t.Fatal("entry exactly two windows old pruned")
	}
	// The table is bounded.
	for i := 0; i < maxTracked+10; i++ {
		s.Apply(Report{Pid: 100 + i, Time: 5000, Clear: true}, Accepted)
	}
	if len(s.last) > maxTracked {
		t.Fatalf("last table has %d entries", len(s.last))
	}
}

// covers: OSC7577-RECORD-001
func TestStoreApplyInvalidOutcome(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	s.Apply(Report{Pid: 1, Time: 1, Argv: []string{"a"}}, Accepted)
	if s.Apply(Report{Pid: 1, Time: 2, Clear: true}, Outcome(42)) != Ignored || len(s.List()) != 1 {
		t.Fatal("unknown outcome changed state")
	}
	// An Accepted report with an invalid program (not from Verify) is refused.
	if s.Apply(Report{Pid: 1, Time: 2, Argv: []string{"./x"}}, Accepted) != Rejected || len(s.List()) != 0 {
		t.Fatal("invalid accepted report stored")
	}
}

// covers: OSC7577-TOKEN-003
func TestStoreHoldsNoToken(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	r, o := Verify([]byte("pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b"), docToken, docNow)
	s.Apply(r, o)
	if dump := fmt.Sprintf("%+v %+v", r, s.List()); strings.Contains(dump, docToken) {
		t.Fatal("token leaked into report or records")
	}
	r3, _ := Verify(signed("pid=1:time=1795543200:argv=Li9h"), docToken, docNow)
	if strings.Contains(r3.Reason, docToken) {
		t.Fatal("token leaked into reason")
	}
}
