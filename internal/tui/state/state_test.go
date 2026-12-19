// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveLoad(t *testing.T) {
	dir := t.TempDir()
	srv := "unix:///tmp/x/server.sock"
	p := Path(dir, srv)
	if got := Load(p, srv); !reflect.DeepEqual(got, File{Version: Version, Server: srv}) {
		t.Fatalf("missing file: %+v", got)
	}
	on := true
	f := File{Server: srv, Session: "session:1", Token: "tok", Sidebar: &on, Recent: []string{"a", "b"},
		Clip: "copied", Scroll: &Scroll{Pane: "block:1", Top: 3, Line: 5, Col: 2, Query: "x", Back: true}}
	if err := Save(p, f); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	if di, _ := os.Stat(filepath.Dir(p)); di.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v, want 0700", di.Mode().Perm())
	}
	f.Version = Version
	if got := Load(p, srv); !reflect.DeepEqual(got, f) {
		t.Errorf("Load = %+v, want %+v", got, f)
	}
	// Nothing but the file is left in the directory.
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Errorf("directory holds %d entries, want 1", len(ents))
	}
	// Another server's file under the same name is not taken.
	if got := Load(p, "other"); got.Session != "" {
		t.Errorf("Load for another server = %+v", got)
	}
	if Path(dir, srv) == Path(dir, "other") {
		t.Error("two servers share a file")
	}
}

func TestLoadBad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.json")
	for _, body := range []string{"", "{", `{"version":99,"server":"s","session":"x"}`, `[1,2]`} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Load(p, "s"); got.Session != "" || got.Version != Version {
			t.Errorf("%q: Load = %+v, want fresh", body, got)
		}
	}
}

// A state directory that exists already is made private too.
func TestSaveTightens(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tui")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(dir, "s.json"), File{Server: "s"}); err != nil {
		t.Fatal(err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v, want 0700", di.Mode().Perm())
	}
}

func TestSaveLimits(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tui", "s.json")
	rec := make([]string, MaxRecent+10)
	for i := range rec {
		rec[i] = "a"
	}
	if err := Save(p, File{Server: "s", Clip: strings.Repeat("x", MaxClip+1), Recent: rec}); err != nil {
		t.Fatal(err)
	}
	got := Load(p, "s")
	if got.Clip != "" || len(got.Recent) != MaxRecent {
		t.Errorf("clip %d bytes, %d recent", len(got.Clip), len(got.Recent))
	}
}
