// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package persist

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// covers: PERSIST-SAVE-001, PERSIST-SAVE-002, PERSIST-PATH-001, PERSIST-FORMAT-001
func TestRoundTrip(t *testing.T) {
	dir := Dir(t.TempDir(), "unix:///tmp/x.sock")
	if s, err := Load(dir); s != nil || err != nil {
		t.Fatalf("empty load = %v, %v", s, err)
	}
	in := &Snapshot{Generation: 2, Sessions: []Session{{ID: "session:1", Label: "w", Windows: []Window{{
		ID: "window:1", Label: "L", Root: &Node{SplitID: "split:1", Direction: "vertical", Ratio: 0.7,
			Before: &Node{Block: &Block{ID: "block:1", Label: "shell", Cwd: "/tmp"}},
			After:  &Node{Block: &Block{ID: "block:2", Label: "side"}}},
	}}}}}
	if err := Save(dir, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(dir)
	if err != nil || out.Version != Version || out.Sessions[0].Windows[0].Root.Before.Block.Cwd != "/tmp" {
		t.Fatalf("load = %+v, %v", out, err)
	}
	fi, _ := os.Stat(filepath.Join(dir, "snapshot.json"))
	di, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Fatalf("modes file %v dir %v", fi.Mode(), di.Mode())
	}
	if Dir("/s", "unix:///a") == Dir("/s", "unix:///b") {
		t.Fatal("different endpoints share a directory")
	}
}

// covers: PERSIST-FORMAT-002, PERSIST-DISCARD-001
func TestNewerFormatRefused(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(`{"version":99,"sessions":[]}`), 0o600)
	if _, err := Load(dir); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("load = %v", err)
	}
	if err := Save(dir, &Snapshot{}); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("save over newer = %v", err)
	}
	if err := Discard(dir); err != nil {
		t.Fatal(err)
	}
	if s, err := Load(dir); s != nil || err != nil {
		t.Fatalf("after discard = %v, %v", s, err)
	}
}
