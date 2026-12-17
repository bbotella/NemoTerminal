// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package status

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func feed(t *testing.T, s *Store, payloads ...string) Change {
	t.Helper()
	var ch Change
	for _, p := range payloads {
		reply, c, err := s.Handle([]byte(p), TermST)
		if err != nil {
			t.Fatalf("Handle(%q): %v", p, err)
		}
		if reply != nil {
			t.Fatalf("Handle(%q) replied %q to a report", p, reply)
		}
		ch = c
	}
	return ch
}

func ids(s *Store) []string {
	var out []string
	for _, r := range s.List() {
		out = append(out, r.ID)
	}
	return out
}

func states(s *Store) map[string]State {
	m := map[string]State{}
	for _, r := range s.List() {
		m[r.ID] = r.State
	}
	return m
}

// covers: OSC7501-RECORD-001
func TestRootAndChildrenCoexist(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=idle", "state=blocked:id=worker/1:kind=question", "state=working:id=worker/2")
	want := map[string]State{"": StateIdle, "worker/1": StateBlocked, "worker/2": StateWorking}
	if got := states(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
	feed(t, s, "state=done:id=worker/1")
	if s.Len() != 3 {
		t.Fatalf("Len = %d, want 3 (one record per id)", s.Len())
	}
}

// covers: OSC7501-RECORD-002
func TestFullReplacement(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=working:app=brew:progress=10:title=VA==:msg=SW5zdGFsbGluZyB1cGRhdGVz", "state=done")
	got, _ := s.Get("")
	if got.State != StateDone || got.App != "" || got.HasMsg || got.HasTitle || got.HasProgress {
		t.Fatalf("record not fully replaced: %+v", got)
	}
}

// covers: OSC7501-RECORD-002
func TestOneProgramExample(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s,
		"state=working:app=brew:msg=SW5zdGFsbGluZyB1cGRhdGVz",
		"state=blocked:kind=auth:app=brew:msg=UGFzc3dvcmQgcmVxdWlyZWQgdG8gaW5zdGFsbCB1cGRhdGVz",
	)
	r, _ := s.Get("")
	if r.State != StateBlocked || r.Kind != KindAuth || r.Msg != "Password required to install updates" {
		t.Fatalf("blocked: %+v", r)
	}
	feed(t, s, "state=working:app=brew:msg=SW5zdGFsbGluZyB1cGRhdGVz")
	if r, _ = s.Get(""); r.Kind != KindNone {
		t.Fatalf("kind survived replacement: %+v", r)
	}
	feed(t, s, "state=done:app=brew:msg=VXBncmFkZWQgMTIgcGFja2FnZXM=")
	s.PromptStart()
	if r, ok := s.Get(""); !ok || r.State != StateDone || r.Msg != "Upgraded 12 packages" || r.App != "brew" {
		t.Fatalf("done record after prompt: %+v %v", r, ok)
	}
}

// covers: OSC7501-RECORD-003
func TestHierarchyNoImplicitParents(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=working:id=a/b/c")
	if got := ids(s); !slices.Equal(got, []string{"a/b/c"}) {
		t.Fatalf("ids = %v; ancestors must not be created", got)
	}
}

// covers: OSC7501-RECORD-004
func TestAppInheritance(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=working:app=deploy", "state=working:id=us-east")
	for _, tc := range []struct{ id, want string }{
		{"", "deploy"}, {"us-east", "deploy"}, {"nope/deeper", "deploy"},
	} {
		if got := s.EffectiveApp(tc.id); got != tc.want {
			t.Errorf("EffectiveApp(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
	feed(t, s, "state=idle:id=us-east/a:app=k8s", "state=idle:id=us-east/a/b", "state=idle:id=us-east/a/b/c/d")
	for _, tc := range []struct{ id, want string }{
		{"us-east/a/b", "k8s"}, {"us-east/a/b/c/d", "k8s"}, {"us-east", "deploy"},
	} {
		if got := s.EffectiveApp(tc.id); got != tc.want {
			t.Errorf("EffectiveApp(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
	// Inheritance follows later changes to ancestors.
	feed(t, s, "state=done")
	if got := s.EffectiveApp("us-east"); got != "" {
		t.Errorf("after root lost app: EffectiveApp = %q", got)
	}
	if r, _ := s.Get("us-east"); r.App != "" {
		t.Errorf("inherited app was copied into the record: %+v", r)
	}
}

// covers: OSC7501-RECORD-005, OSC7501-RECORD-008
func TestClearSubtree(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=idle", "state=idle:id=build", "state=idle:id=build/test", "state=idle:id=build/test/unit",
		"state=idle:id=build2", "state=idle:id=build-x", "state=idle:id=other")
	ch := feed(t, s, "state=clear:id=build")
	if want := []string{"build", "build/test", "build/test/unit"}; !slices.Equal(ch.Removed, want) {
		t.Fatalf("Removed = %v, want %v", ch.Removed, want)
	}
	if ch.Updated || ch.Evicted != nil {
		t.Fatalf("clear change = %+v", ch)
	}
	if got, want := ids(s), []string{"", "build-x", "build2", "other"}; !slices.Equal(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	ch = feed(t, s, "state=clear:id=missing")
	if len(ch.Removed) != 0 || s.Len() != 4 {
		t.Fatalf("clearing a missing id changed something: %+v", ch)
	}
	// Clearing a child leaves its parent.
	feed(t, s, "state=idle:id=p", "state=idle:id=p/c", "state=clear:id=p/c")
	if _, ok := s.Get("p"); !ok {
		t.Fatal("clearing a child removed its parent")
	}
}

// covers: OSC7501-RECORD-005
func TestSeveralRecordsExample(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s,
		"state=working:app=deploy:msg=RGVwbG95aW5nIHYyLjQuMQ==",
		"state=working:id=us-east:title=VVMgRWFzdA==:progress=40:msg=UHVzaGluZyBpbWFnZQ==",
		"state=blocked:kind=permission:id=eu-west:title=RVUgV2VzdA==:msg=QXBwcm92ZSBkZXBsb3kgdG8gZXUtd2VzdCAocHJvZHVjdGlvbik/",
	)
	if r, _ := s.Get(""); r.State != StateWorking {
		t.Fatalf("root = %+v", r)
	}
	if s.EffectiveApp("eu-west") != "deploy" {
		t.Fatal("region does not inherit app=deploy")
	}
	feed(t, s,
		"state=done:id=us-east:title=VVMgRWFzdA==:msg=SGVhbHRoeQ==",
		"state=clear:id=us-east",
		"state=clear:id=eu-west",
		"state=done:app=deploy:msg=RGVwbG95ZWQgdG8gMyByZWdpb25z",
	)
	list := s.List()
	if len(list) != 1 || list[0].ID != "" || list[0].Msg != "Deployed to 3 regions" {
		t.Fatalf("final records = %+v", list)
	}
}

// covers: OSC7501-RECORD-006
func TestClearAll(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=done", "state=idle:id=a", "state=error:id=a/b", "state=working:id=z")
	ch := feed(t, s, "state=clear")
	if want := []string{"", "a", "a/b", "z"}; !slices.Equal(ch.Removed, want) {
		t.Fatalf("Removed = %v, want %v", ch.Removed, want)
	}
	if s.Len() != 0 {
		t.Fatalf("Len = %d", s.Len())
	}
}

// covers: OSC7501-RECORD-007
func TestListingOrder(t *testing.T) {
	s := NewStore(Options{})
	for _, id := range []string{"b", "a-b", "a/b", "a", "A", "a/b/c", "a/a", "a.b"} {
		feed(t, s, "state=idle:id="+id)
	}
	feed(t, s, "state=idle")
	want := []string{"", "A", "a", "a/a", "a/b", "a/b/c", "a-b", "a.b", "b"}
	if got := ids(s); !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := 0; i < 5; i++ {
		if got := ids(s); !slices.Equal(got, want) {
			t.Fatalf("order not deterministic: %v", got)
		}
	}
}

// covers: OSC7501-RECORD-008
func TestChangeReportsUpdate(t *testing.T) {
	s := NewStore(Options{})
	ch := feed(t, s, "state=working:id=x:progress=3")
	if !ch.Updated || ch.Record.ID != "x" || ch.Record.Progress != 3 || !ch.Record.HasProgress {
		t.Fatalf("change = %+v", ch)
	}
	if r, _ := s.Get("x"); r != ch.Record {
		t.Fatalf("change record %+v differs from stored %+v", ch.Record, r)
	}
}

// covers: OSC7501-PARSE-006
func TestRejectedReportsChangeNothing(t *testing.T) {
	s := NewStore(Options{MaxRecords: 64})
	for i := 0; i < 64; i++ {
		feed(t, s, fmt.Sprintf("state=idle:id=r%d", i))
	}
	before := s.List()
	for _, p := range []string{
		"app=x", "state=nap", "state=idle:id=a//b", "state=idle:id=new:msg=S",
		"state=idle:id=new:msg=YQli", "state=clear:abcdefghijklmnopq=1", "state=clear:msg=/w==",
		"state=working:id=new:app=" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	} {
		reply, ch, err := s.Handle([]byte(p), TermST)
		if err == nil || reply != nil || !reflect.DeepEqual(ch, Change{}) {
			t.Fatalf("Handle(%q) = %q, %+v, %v", p, reply, ch, err)
		}
	}
	if !reflect.DeepEqual(s.List(), before) {
		t.Fatal("a rejected report changed the store")
	}
	// The LRU order is also untouched: the next new record evicts r0.
	ch := feed(t, s, "state=idle:id=fresh")
	if !slices.Equal(ch.Evicted, []string{"r0"}) {
		t.Fatalf("Evicted = %v", ch.Evicted)
	}
	// Apply validates hand-built reports.
	if _, err := s.Apply(Report{State: StateIdle, ID: "bad id"}); err == nil {
		t.Fatal("Apply accepted an invalid report")
	}
}

// covers: OSC7501-LIFE-001
func TestNoHeartbeat(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=working", "state=blocked:id=b")
	for i := 0; i < 1000; i++ {
		s.List()
		s.Get("")
	}
	if s.Len() != 2 {
		t.Fatal("records expired without an event")
	}
}

func lifetimeStore(t *testing.T, keepIdle bool) *Store {
	s := NewStore(Options{KeepIdle: keepIdle})
	feed(t, s, "state=working", "state=blocked:id=b", "state=done:id=d", "state=error:id=e", "state=idle:id=i",
		"state=working:id=d/w")
	return s
}

func TestLifetimeEvents(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keepIdle bool
		event    func(*Store) []string
		removed  []string
		left     []string
	}{
		// covers: OSC7501-LIFE-002, OSC7501-LIFE-004
		{"exit", false, (*Store).ProcessExit, []string{"", "b", "d/w", "i"}, []string{"d", "e"}},
		// covers: OSC7501-LIFE-003, OSC7501-LIFE-004
		{"prompt", false, (*Store).PromptStart, []string{"", "b", "d/w", "i"}, []string{"d", "e"}},
		// covers: OSC7501-LIFE-002, OSC7501-LIFE-004
		{"exit keep idle", true, (*Store).ProcessExit, []string{"", "b", "d/w"}, []string{"d", "e", "i"}},
		// covers: OSC7501-LIFE-003, OSC7501-LIFE-004
		{"prompt keep idle", true, (*Store).PromptStart, []string{"", "b", "d/w"}, []string{"d", "e", "i"}},
		// covers: OSC7501-LIFE-005, OSC7501-RECORD-008
		{"ris", false, (*Store).Reset, []string{"", "b", "d", "d/w", "e", "i"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := lifetimeStore(t, tc.keepIdle)
			if got := tc.event(s); !slices.Equal(got, tc.removed) {
				t.Fatalf("removed = %v, want %v", got, tc.removed)
			}
			if got := ids(s); !slices.Equal(got, tc.left) {
				t.Fatalf("left = %v, want %v", got, tc.left)
			}
		})
	}
}

// covers: OSC7501-LIFE-006
func TestSoftResetKeepsEverything(t *testing.T) {
	s := lifetimeStore(t, false)
	before := s.List()
	s.SoftReset()
	if !reflect.DeepEqual(s.List(), before) || !s.ReportSeen() {
		t.Fatal("DECSTR changed the store")
	}
}

// covers: OSC7501-LIFE-007, OSC7501-LIFE-005
func TestOSC94Flag(t *testing.T) {
	s := NewStore(Options{})
	if s.ReportSeen() {
		t.Fatal("new store has flag set")
	}
	s.Handle([]byte("?"), TermST)
	s.Handle([]byte("state=bogus"), TermST)
	if s.ReportSeen() {
		t.Fatal("query or ignored report set the flag")
	}
	feed(t, s, "state=clear")
	if !s.ReportSeen() {
		t.Fatal("clear report did not set the flag")
	}
	s.ProcessExit()
	s.PromptStart()
	s.SoftReset()
	if !s.ReportSeen() {
		t.Fatal("flag reset by something other than RIS")
	}
	s.Reset()
	if s.ReportSeen() {
		t.Fatal("RIS did not reset the flag")
	}
}

func TestQuery(t *testing.T) {
	for _, tc := range []struct {
		term Terminator
		want string
	}{
		// covers: OSC7501-QUERY-002, OSC7501-QUERY-003
		{TermST, "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"},
		// covers: OSC7501-QUERY-002, OSC7501-QUERY-003
		{TermBEL, "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x07"},
	} {
		s := NewStore(Options{})
		reply, ch, err := s.Handle([]byte("?"), tc.term)
		if err != nil || string(reply) != tc.want || !reflect.DeepEqual(ch, Change{}) {
			t.Fatalf("Handle(?) = %q, %+v, %v", reply, ch, err)
		}
		if string(QueryReply(tc.term)) != tc.want {
			t.Fatalf("QueryReply = %q", QueryReply(tc.term))
		}
		// The reply parses as a query on the program side and its pairs read back.
		r, term, err := ParseSequence(reply)
		if err != nil || !r.Query || term != tc.term {
			t.Fatalf("reply does not parse as a query: %+v %v", r, err)
		}
	}
}

// covers: OSC7501-QUERY-004, OSC7501-QUERY-001
func TestOnlyQueryReplies(t *testing.T) {
	s := NewStore(Options{})
	feed(t, s, "state=working:id=secret:app=leak:title=c2VjcmV0:msg=c2VjcmV0")
	for _, p := range []string{"state=done:id=secret", "state=nope", "state=idle:msg=S", "", "state=clear:id=zz"} {
		if reply, _, _ := s.Handle([]byte(p), TermBEL); reply != nil {
			t.Fatalf("report %q produced reply %q", p, reply)
		}
	}
	before := s.List()
	reply, _, _ := s.Handle([]byte("?:id=secret"), TermST)
	if string(reply) != string(QueryReply(TermST)) {
		t.Fatalf("reply = %q", reply)
	}
	if !reflect.DeepEqual(s.List(), before) {
		t.Fatal("query changed records")
	}
	if ch, err := s.Apply(Report{Query: true}); err != nil || !reflect.DeepEqual(ch, Change{}) {
		t.Fatalf("Apply(query) = %+v, %v", ch, err)
	}
}

// covers: OSC7501-LIMIT-007
func TestCapacity(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{0, 256}, {-5, 64}, {1, 64}, {64, 64}, {100, 100}, {256, 256}, {10000, 256},
	} {
		if got := NewStore(Options{MaxRecords: tc.in}).Cap(); got != tc.want {
			t.Errorf("Cap(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
	s := NewStore(Options{})
	for i := 0; i < 300; i++ {
		feed(t, s, fmt.Sprintf("state=idle:id=n%d", i))
		if s.Len() > MaxRecords {
			t.Fatalf("Len = %d", s.Len())
		}
	}
	if s.Len() != MaxRecords {
		t.Fatalf("Len = %d, want %d", s.Len(), MaxRecords)
	}
}

// covers: OSC7501-LIMIT-008
func TestEvictionLRU(t *testing.T) {
	s := NewStore(Options{MaxRecords: 64})
	for i := 0; i < 64; i++ {
		feed(t, s, fmt.Sprintf("state=idle:id=r%d", i))
	}
	// Replacing an existing record evicts nothing and refreshes it.
	ch := feed(t, s, "state=done:id=r0")
	if ch.Evicted != nil || s.Len() != 64 {
		t.Fatalf("replacement evicted %v", ch.Evicted)
	}
	// The prompt drops the idle records r1..r63; recreate them in order.
	s.PromptStart()
	for i := 1; i < 64; i++ {
		feed(t, s, fmt.Sprintf("state=done:id=r%d", i))
	}
	feed(t, s, "state=done:id=r0") // r0 most recent; r1 least recent
	ch = feed(t, s, "state=working:id=new")
	if !slices.Equal(ch.Evicted, []string{"r1"}) || !ch.Updated {
		t.Fatalf("Evicted = %v, want [r1]", ch.Evicted)
	}
	if _, ok := s.Get("r1"); ok {
		t.Fatal("r1 still present")
	}
	// Freed capacity is reused without eviction.
	feed(t, s, "state=clear:id=r2")
	if ch = feed(t, s, "state=idle:id=another"); ch.Evicted != nil {
		t.Fatalf("evicted %v despite free slot", ch.Evicted)
	}
	// Eviction can remove the root.
	s = NewStore(Options{MaxRecords: 64})
	feed(t, s, "state=done")
	for i := 0; i < 64; i++ {
		feed(t, s, fmt.Sprintf("state=done:id=x%d", i))
	}
	if _, ok := s.Get(""); ok {
		t.Fatal("root should have been evicted as least recently updated")
	}
}

// covers: OSC7501-RECORD-007
func TestCompareIDs(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"", "", 0}, {"", "a", -1}, {"a", "", 1}, {"a", "a/b", -1}, {"a/b", "a-b", -1},
		{"a/b", "a/b", 0}, {"a/c", "a/b/z", 1}, {"B", "a", -1},
	} {
		if got := CompareIDs(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareIDs(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
