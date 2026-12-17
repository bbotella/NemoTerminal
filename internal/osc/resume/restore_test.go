// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildCommand(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	base := RestoreEnv{UID: testUID, FallbackDir: "/fallback", Env: []string{"PATH=/bin", "OSC7577_TOKEN=old-old-old-old-old-old"}}
	rec := func(argv []string, cwd string) Record {
		return Record{Pid: 1, Time: docTime, Argv: argv, Cwd: cwd, UID: testUID}
	}
	evil := []string{"echo", "$(reboot)", "a; b", "'q'", "", "x y"}
	cases := []struct {
		name    string
		rec     Record
		env     RestoreEnv
		err     error
		wantDir string
	}{
		// covers: OSC7577-RESTORE-001
		{"argv unchanged", rec(evil, ""), base, nil, "/fallback"},
		// covers: OSC7577-RESTORE-003
		{"no cwd, no fallback", rec([]string{"vim"}, ""), RestoreEnv{UID: testUID}, ErrNoDir, ""},
		// covers: OSC7577-RESTORE-003
		{"cwd exists", rec([]string{"vim"}, dir), base, nil, dir},
		// covers: OSC7577-RESTORE-003
		{"cwd missing", rec([]string{"vim"}, filepath.Join(dir, "gone")), base, ErrCwdMissing, ""},
		// covers: OSC7577-RESTORE-003
		{"cwd is file", rec([]string{"vim"}, file), base, ErrCwdMissing, ""},
		// covers: OSC7577-RESTORE-003
		{"stat hook", rec([]string{"vim"}, "/virtual"), RestoreEnv{UID: testUID, Stat: func(string) (fs.FileInfo, error) { return os.Stat(dir) }}, nil, "/virtual"},
		// covers: OSC7577-RESTORE-004
		{"root refused", Record{Pid: 1, Argv: []string{"vim"}, UID: 0}, RestoreEnv{UID: 0}, ErrRoot, ""},
		// covers: OSC7577-RESTORE-004
		{"other user", Record{Pid: 1, Argv: []string{"vim"}, UID: 1000}, base, ErrUserMismatch, ""},
		// covers: OSC7577-RESTORE-005
		{"in flight", Record{Pid: 1, Argv: []string{"vim"}, UID: testUID, InFlight: true}, base, ErrInFlight, ""},
		// covers: OSC7577-RESTORE-001
		{"bad program", rec([]string{"./x"}, ""), base, ErrBadRecord, ""},
		// covers: OSC7577-RESTORE-001
		{"empty argv", rec(nil, ""), base, ErrBadRecord, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd, err := BuildCommand(c.rec, c.env)
			if !errors.Is(err, c.err) {
				t.Fatalf("err %v, want %v", err, c.err)
			}
			if err != nil {
				return
			}
			if !reflect.DeepEqual(cmd.Args, c.rec.Argv) || cmd.Dir != c.wantDir {
				t.Fatalf("got %+v", cmd)
			}
			if len(cmd.Args) > 0 {
				cmd.Args[0] = "mutated"
				if c.rec.Argv[0] == "mutated" {
					t.Fatal("Args aliases the record")
				}
			}
		})
	}
}

// covers: OSC7577-RESTORE-006, OSC7577-TOKEN-002, OSC7577-TOKEN-003, OSC7577-VALIDATE-008
func TestBuildCommandFreshEnv(t *testing.T) {
	env := RestoreEnv{UID: testUID, FallbackDir: "/", Env: []string{"PATH=/bin", "OSC7577_TOKEN=old-old-old-old-old-old"}}
	rec := Record{Pid: 1, Argv: []string{"vim"}, UID: testUID}
	a, err := BuildCommand(rec, env)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := BuildCommand(rec, env)
	if !ValidToken(a.Token) || a.Token == b.Token {
		t.Fatal("token not fresh per start")
	}
	want := []string{"PATH=/bin", EnvToken + "=" + a.Token}
	if !reflect.DeepEqual(a.Env, want) {
		t.Fatalf("env %q", a.Env)
	}
}

func TestLookPath(t *testing.T) {
	execs := map[string]bool{"/usr/bin/vim": true, "/opt/bin/vim": true, "/usr/bin/eval": true, "rel/vim": true}
	isExec := func(p string) bool { return execs[p] }
	cases := []struct {
		name, prog, path, want string
		err                    error
	}{
		// covers: OSC7577-RESTORE-002
		{"first match", "vim", "/opt/bin:/usr/bin", "/opt/bin/vim", nil},
		// covers: OSC7577-RESTORE-002
		{"order", "vim", "/usr/bin:/opt/bin", "/usr/bin/vim", nil},
		// covers: OSC7577-RESTORE-002
		{"absolute as is", "/somewhere/else", "", "/somewhere/else", nil},
		// covers: OSC7577-RESTORE-002
		{"relative entries skipped", "vim", "rel::.", "", ErrNotFound},
		// covers: OSC7577-RESTORE-002
		{"builtin name resolves to PATH program", "eval", "/usr/bin", "/usr/bin/eval", nil},
		// covers: OSC7577-RESTORE-002
		{"not found", "nope", "/usr/bin", "", ErrNotFound},
		// covers: OSC7577-RESTORE-002
		{"relative program refused", "./vim", "/usr/bin", "", ErrBadRecord},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LookPath(c.prog, c.path, isExec)
			if got != c.want || !errors.Is(err, c.err) {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

// covers: OSC7577-RESTORE-002
func TestLookPathDefault(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tool")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LookPath("tool", dir, nil); err != nil || got != p {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := LookPath("data", dir, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal("non-executable file resolved")
	}
}

// covers: OSC7577-RESTORE-005
func TestNoRetry(t *testing.T) {
	s := NewStore(StoreConfig{UID: testUID})
	s.Apply(Report{Pid: 10, Time: 1, Argv: []string{"vim"}}, Accepted)
	s.Apply(Report{Pid: 11, Time: 1, Argv: []string{"emacs"}}, Accepted)

	r, ok := s.Begin(10)
	if !ok || !r.InFlight {
		t.Fatal("Begin failed")
	}
	if _, ok := s.Begin(10); ok {
		t.Fatal("second Begin allowed")
	}
	if _, err := BuildCommand(r, RestoreEnv{UID: testUID}); !errors.Is(err, ErrInFlight) {
		t.Fatal("in-flight record buildable")
	}
	// Failure removes the record for good.
	s.Finish(10, 0, false)
	if _, ok := s.Get(10); ok {
		t.Fatal("failed record kept")
	}
	// Success moves the record to the new process.
	if _, ok := s.Begin(11); !ok {
		t.Fatal("Begin 11")
	}
	s.Finish(11, 2000, true)
	got, ok := s.Get(2000)
	if _, old := s.Get(11); old || !ok || got.InFlight || got.Argv[0] != "emacs" {
		t.Fatalf("after success: %+v", s.List())
	}
	// Finish without Begin does nothing.
	s.Finish(2000, 3000, true)
	if _, ok := s.Get(2000); !ok {
		t.Fatal("Finish without Begin moved record")
	}
	// A record persisted in flight (crash during the attempt) is removed on
	// load, not resumed, so it does not hold a slot forever.
	s2 := NewStore(StoreConfig{UID: testUID})
	dropped := s2.Load([]Record{
		{Pid: 5, Argv: []string{"vim"}, UID: testUID, InFlight: true},
		{Pid: 6, Argv: []string{"./bad"}},
		{Pid: 0, Argv: []string{"x"}},
		{Pid: 7, Argv: []string{"emacs"}, UID: testUID},
	})
	if dropped != 3 {
		t.Fatalf("Load dropped %d, want 3", dropped)
	}
	if l := s2.List(); len(l) != 1 || l[0].Pid != 7 || l[0].InFlight {
		t.Fatalf("Load: %+v", l)
	}
	if _, ok := s2.Get(5); ok {
		t.Fatal("in-flight record kept")
	}
	if _, ok := s2.Begin(5); ok {
		t.Fatal("crashed attempt retried")
	}
}

// covers: OSC7577-RESTORE-005
func TestLoadInFlightFreesSlot(t *testing.T) {
	var recs []Record
	for i := 1; i <= MaxRecords; i++ {
		recs = append(recs, Record{Pid: i, Argv: []string{"a"}, UID: testUID, InFlight: i == 1})
	}
	s := NewStore(StoreConfig{UID: testUID})
	if d := s.Load(recs); d != 1 {
		t.Fatalf("dropped %d", d)
	}
	// The slot the in-flight record would have held is free for a new pid.
	if o := s.Apply(Report{Pid: 9999, Time: 1, Argv: []string{"vim"}}, Accepted); o != Accepted {
		t.Fatalf("new record refused: %v", o)
	}
}

// covers: OSC7577-RECORD-005
func TestLoadCapacity(t *testing.T) {
	var recs []Record
	for i := 1; i <= MaxRecords+5; i++ {
		recs = append(recs, Record{Pid: i, Argv: []string{"a"}})
	}
	s := NewStore(StoreConfig{UID: testUID})
	if d := s.Load(recs); d != 5 {
		t.Fatalf("dropped %d, want 5", d)
	}
	if len(s.List()) != MaxRecords {
		t.Fatal("Load exceeded capacity")
	}
}

// covers: OSC7577-SEC-002
func TestRecordFileMode(t *testing.T) {
	if RecordFileMode != 0o600 || RecordFileMode&0o077 != 0 {
		t.Fatalf("mode %o", RecordFileMode)
	}
}

func TestDisplay(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		// covers: OSC7577-SEC-003
		{[]string{"vim", "a b"}, `"vim" "a b"`},
		// covers: OSC7577-SEC-003
		{[]string{"cat", "evil" + string(rune(0x202e)) + "txt.sh"}, "\"cat\" \"evil\\u202etxt.sh\""},
		// covers: OSC7577-SEC-003
		{[]string{"x", ""}, `"x" ""`},
		// covers: OSC7577-SEC-003
		{[]string{"héllo"}, `"héllo"`},
	}
	for _, c := range cases {
		got := Display(c.argv)
		if got != c.want {
			t.Errorf("Display(%q) = %s, want %s", c.argv, got, c.want)
		}
		if strings.ContainsRune(got, rune(0x202e)) {
			t.Error("format character not escaped")
		}
	}
}
