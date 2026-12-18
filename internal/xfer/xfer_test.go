// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package xfer

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, p, s string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// pack is what a sender would stream for roots.
func pack(t *testing.T, roots ...string) (*bytes.Buffer, Plan) {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	var p Plan
	for _, r := range roots {
		n, s, err := Count(r, true)
		if err != nil {
			t.Fatal(err)
		}
		p.Roots++
		p.Entries += n
		p.Size += s
		if err := Send(tw, r, filepath.Base(r), true); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &b, p
}

// covers: FS-UP-002
func TestRoundTrip(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, "d", "x.sh"), "run", 0o750)
	write(t, filepath.Join(src, "d", "sub", "y"), "yy", 0o600)
	when := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(src, "d", "x.sh"), when, when); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("x.sh", filepath.Join(src, "d", "ln")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(src, "d", "pipe"), 0o600); err != nil {
		t.Log("no FIFO:", err)
	}
	b, p := pack(t, filepath.Join(src, "d"))
	if p.Entries != 5 || p.Size != 5 {
		t.Fatalf("counted %+v", p)
	}
	// Something already there is merged into.
	write(t, filepath.Join(dst, "d", "keep"), "k", 0o644)
	p.Dest, p.Into = dst, true
	if err := Receive(b, p); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dst, "d", "x.sh"))
	if err != nil || st.Mode().Perm() != 0o750 || !st.ModTime().Equal(when) {
		t.Errorf("x.sh: %v %v %v", err, st.Mode(), st.ModTime())
	}
	if l, _ := os.Readlink(filepath.Join(dst, "d", "ln")); l != "x.sh" {
		t.Errorf("link reads %q", l)
	}
	for _, f := range []string{"d/keep", "d/sub/y"} {
		if _, err := os.Stat(filepath.Join(dst, f)); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dst, "d", "pipe")); err == nil {
		t.Error("the FIFO was copied")
	}
	left, _ := os.ReadDir(dst)
	for _, e := range left {
		if strings.HasPrefix(e.Name(), ".nemo-cp-") {
			t.Error("staging left behind")
		}
	}
}

func TestRenameAndReplace(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, "a"), "new", 0o644)
	write(t, filepath.Join(dst, "b"), "old", 0o644)
	b, p := pack(t, filepath.Join(src, "a"))
	p.Dest = filepath.Join(dst, "b")
	if err := Receive(b, p); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "b")); string(got) != "new" {
		t.Errorf("b holds %q", got)
	}
}

// covers: FS-UP-002
// A file meeting a directory, or a tar that is not what was announced,
// changes nothing.
func TestRefusals(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "d", "f"), "f", 0o644)
	write(t, filepath.Join(src, "d", "g"), "g", 0o644)
	for name, setup := range map[string]func(dst string, p *Plan){
		"file where a dir goes": func(dst string, p *Plan) { write(t, filepath.Join(dst, "d", "f", "x"), "x", 0o644) },
		"dir where a file goes": func(dst string, p *Plan) { write(t, filepath.Join(dst, "d"), "x", 0o644) },
		"fewer entries":         func(dst string, p *Plan) { p.Entries++ },
		"more bytes":            func(dst string, p *Plan) { p.Size-- },
		"more roots":            func(dst string, p *Plan) { p.Roots = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			dst := t.TempDir()
			b, p := pack(t, filepath.Join(src, "d"))
			p.Dest, p.Into = dst, true
			setup(dst, &p)
			before := listing(t, dst)
			if err := Receive(b, p); err == nil {
				t.Fatal("accepted")
			}
			if after := listing(t, dst); after != before {
				t.Errorf("changed:\n%s\n->\n%s", before, after)
			}
		})
	}
}

func TestUnsafeNames(t *testing.T) {
	for _, name := range []string{"../x", "/abs", "a/../../x", "./a"} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("x"))
		_ = tw.Close()
		dst := t.TempDir()
		if err := Receive(&b, Plan{Dest: dst, Into: true, Roots: 1, Entries: 1, Size: 1}); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

func listing(t *testing.T, dir string) string {
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil {
			out = append(out, strings.TrimPrefix(p, dir)+" "+info.Mode().String())
		}
		return nil
	})
	return strings.Join(out, "\n")
}

// covers: FS-UP-002
// A tar cannot write through a link that one of its own entries made: the
// link would lead the next entries out of the destination.
func TestNoWritingThroughLinks(t *testing.T) {
	outside := t.TempDir()
	for _, tc := range []struct {
		name  string
		typ   byte
		write bool
	}{
		{"a/link/victim/pwned", tar.TypeReg, true},
		{"a/link/pwned", tar.TypeReg, true},
		{"a/link/newdir", tar.TypeDir, false},
	} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		_ = tw.WriteHeader(&tar.Header{Name: "a/", Mode: 0o755, Typeflag: tar.TypeDir})
		_ = tw.WriteHeader(&tar.Header{Name: "a/link", Linkname: outside, Typeflag: tar.TypeSymlink})
		h := &tar.Header{Name: tc.name, Mode: 0o644, Typeflag: tc.typ}
		if tc.write {
			h.Size = 1
		}
		_ = tw.WriteHeader(h)
		if tc.write {
			_, _ = tw.Write([]byte("x"))
		}
		_ = tw.Close()
		if err := os.MkdirAll(filepath.Join(outside, "victim"), 0o755); err != nil {
			t.Fatal(err)
		}
		dst := t.TempDir()
		err := Receive(&b, Plan{Dest: dst, Into: true, Roots: 1, Entries: 3, Size: h.Size})
		if err == nil || !strings.Contains(err.Error(), "comes before its directory") {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		if got := listing(t, outside); got != " "+mustMode(t, outside)+"\n/victim "+mustMode(t, filepath.Join(outside, "victim")) {
			t.Errorf("%s: something was made outside the destination:\n%s", tc.name, got)
		}
		if got := listing(t, dst); got != " "+mustMode(t, dst) {
			t.Errorf("%s: the destination changed:\n%s", tc.name, got)
		}
	}
}

func mustMode(t *testing.T, p string) string {
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().String()
}
