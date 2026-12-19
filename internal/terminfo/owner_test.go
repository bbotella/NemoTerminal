// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// synthEntry builds a compiled terminfo entry in the legacy format with no
// standard capabilities and the given extended strings, without tic.
func synthEntry(names string, ext map[string]string) []byte {
	var b bytes.Buffer
	w := func(v int) { _ = binary.Write(&b, binary.LittleEndian, int16(v)) }
	keys := make([]string, 0, len(ext))
	for k := range ext {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var vals, nms bytes.Buffer
	var voff, noff []int
	for _, k := range keys {
		voff = append(voff, vals.Len())
		vals.WriteString(ext[k] + "\x00")
		noff = append(noff, nms.Len())
		nms.WriteString(k + "\x00")
	}
	w(0o432)
	w(len(names) + 1)
	w(0)
	w(0)
	w(0)
	w(0)
	b.WriteString(names + "\x00")
	if b.Len()%2 == 1 {
		b.WriteByte(0)
	}
	if len(keys) == 0 {
		return b.Bytes()
	}
	w(0)
	w(0)
	w(len(keys))
	w(2 * len(keys))
	w(vals.Len() + nms.Len())
	for _, o := range voff {
		w(o)
	}
	for _, o := range noff {
		w(o)
	}
	b.Write(vals.Bytes())
	b.Write(nms.Bytes())
	return b.Bytes()
}

func put(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// otherSource is a made-up entry under nemo's name, standing for another
// program's xterm-rex: it lists keypad transmit mode, which nemo's lacks.
const otherSource = "xterm-rex|rex|made-up entry of another program,\n\tam, cols#80, lines#24, bel=^G, smkx=\\E[?1h\\E=, rmkx=\\E[?1l\\E>, kcuu1=\\EOA,\n"

// installOther compiles otherSource with tic straight into the test home's
// ~/.terminfo, as another program's installer would, and returns its
// xterm-rex files and their bytes (only those it wrote: tic writes the
// layout of its platform).
func installOther(t *testing.T, e Env) map[string][]byte {
	t.Helper()
	src := filepath.Join(t.TempDir(), "other.ti")
	if err := os.WriteFile(src, []byte(otherSource), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(bin(e), "tic"), "-x", "-o", e.TerminfoHome(), src)
	cmd.Env = []string{"HOME=" + e.Home, "PATH=" + e.Path, "TERMINFO="}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tic: %v %s", err, out)
	}
	got := map[string][]byte{}
	for _, p := range entryPaths(e.TerminfoHome(), Name) {
		if b, err := os.ReadFile(p); err == nil && fileOwner(p) == OwnerOther {
			got[p] = b
		}
	}
	if len(got) == 0 {
		t.Fatal("tic wrote no xterm-rex")
	}
	return got
}

// ticPrograms lists the tic programs to try: the one on PATH and, when
// installed, Homebrew's ncurses 6.x.
func ticPrograms() []string {
	var out []string
	if p, err := exec.LookPath("tic"); err == nil {
		out = append(out, p)
	}
	for _, p := range []string{"/opt/homebrew/opt/ncurses/bin/tic", "/usr/local/opt/ncurses/bin/tic"} {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// covers: TI-ENTRY-003
func TestMarker(t *testing.T) {
	if !strings.Contains(Source(), "\t"+MarkerCap+"="+Revision+",\n") {
		t.Fatalf("the source does not carry %s=%s", MarkerCap, Revision)
	}
	if got := strings.Join(entryNames(), ","); got != "xterm-rex,nemo" {
		t.Errorf("entry names %q", got)
	}
	// The reader, on files built without tic.
	dir := t.TempDir()
	mine := filepath.Join(dir, "mine")
	put(t, mine, synthEntry("xterm-rex|x", map[string]string{"AA": "zz", MarkerCap: "7", "XY": ""}))
	if ext, err := extStrings(read2(t, mine)); err != nil || ext[MarkerCap] != "7" || ext["AA"] != "zz" || len(ext) != 3 {
		t.Errorf("ext %v %v", ext, err)
	}
	for name, data := range map[string][]byte{
		"plain":   synthEntry("xterm-rex|x", nil),
		"other":   synthEntry("xterm-rex|x", map[string]string{"Rex": "1"}),
		"garbage": []byte("not terminfo at all"),
		"short":   {0x1a, 0x01, 0xff},
	} {
		p := filepath.Join(dir, name)
		put(t, p, data)
		if o := fileOwner(p); o != OwnerOther {
			t.Errorf("%s: owner %v", name, o)
		}
	}
	if o := fileOwner(mine); o != OwnerNemo {
		t.Errorf("marked file: owner %v", o)
	}
	if o := fileOwner(filepath.Join(dir, "absent")); o != OwnerNone {
		t.Errorf("absent file: owner %v", o)
	}
	if o := fileOwner(dir); o != OwnerOther {
		t.Errorf("a directory: owner %v", o)
	}

	// Every tic here keeps the marker, and infocmp shows it.
	tics := ticPrograms()
	if len(tics) == 0 {
		t.Skip("no tic here")
	}
	for _, tic := range tics {
		out := t.TempDir()
		src := filepath.Join(t.TempDir(), "xterm-rex.ti")
		if err := os.WriteFile(src, []byte(Source()), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(tic, "-x", "-o", out, src)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "TERMINFO="}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", tic, err, b)
		}
		for _, n := range entryNames() {
			if o := dirOwner(out, n); o != OwnerNemo {
				t.Errorf("%s: %s compiled by tic has owner %v", tic, n, o)
			}
		}
		infocmp := filepath.Join(filepath.Dir(tic), "infocmp")
		cmd = exec.Command(infocmp, "-x", Name)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "TERMINFO=" + out}
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", infocmp, err)
		}
		if !strings.Contains(string(b), MarkerCap+"="+Revision+",") {
			t.Errorf("%s does not show the marker:\n%s", infocmp, b)
		}
	}
}

func read2(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// covers: TI-SETUP-005, TI-PICK-004, TI-REMOVE-002, TI-STATUS-002
func TestOtherEntry(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	other := installOther(t, e)
	unchanged := func(what string) {
		t.Helper()
		for p, b := range other {
			if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, b) {
				t.Fatalf("%s: %s changed", what, p)
			}
		}
	}

	// Without --force the other entry stays; the guard is still set up.
	if r := Auto(e); r.Owner != OwnerOther || r.Term != Fallback || !strings.Contains(r.Reason, "not nemo's") {
		t.Fatalf("auto with another entry: %+v", r)
	}
	res, err := Setup(e, SetupOptions{DryRun: true})
	if err != nil || res.Entry.Status != StOtherKept || len(res.Entry.Kept) == 0 {
		t.Fatalf("dry run: %v %+v", err, res.Entry)
	}
	res, err = Setup(e, SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.Status != StOtherKept || len(res.Entry.Kept) != len(other) || res.Entry.Saved != nil ||
		res.Guard.Status != StWritten || res.Include.Status != StAdded || !res.Verification.DowngradeInEffect {
		t.Fatalf("setup: %+v %+v %+v %+v", res.Entry, res.Guard, res.Include, res.Verification)
	}
	unchanged("setup")
	// nemo's other name is still installed.
	if dirOwner(e.TerminfoHome(), "nemo") != OwnerNemo {
		t.Error("nemo's own name was not installed")
	}
	if d := Decide(e); d.Term != Fallback {
		t.Errorf("panes must not get another program's %s: %+v", Name, d)
	}
	r := Status(e)
	if r.EntryOwner != "other" || r.Term != Fallback || !strings.HasPrefix(r.Conclusion, "Not ready: a different") ||
		!strings.Contains(r.Fix, "--force") || r.Guard != GuardActive {
		t.Errorf("status: %+v", r)
	}
	// The override still wins.
	e.Mode, e.ModeVar = Name, "NEMO_TERM"
	if d := Decide(e); d.Term != Name {
		t.Errorf("NEMO_TERM: %+v", d)
	}
	e.Mode, e.ModeVar = "", ""

	// --force saves a copy and installs nemo's.
	res, err = Setup(e, SetupOptions{Force: true, DryRun: true})
	if err != nil || res.Entry.Status != StWouldInstall || len(res.Entry.Saved) != len(other) {
		t.Fatalf("force dry run: %v %+v", err, res.Entry)
	}
	unchanged("force dry run")
	res, err = Setup(e, SetupOptions{Force: true})
	if err != nil || res.Entry.Status != StInstalled || len(res.Entry.Saved) != len(other) {
		t.Fatalf("force: %v %+v", err, res.Entry)
	}
	for p, b := range other {
		if got := read2(t, p+".orig"); !bytes.Equal(got, b) {
			t.Errorf("%s.orig is not the other entry", p)
		}
	}
	if dirOwner(e.TerminfoHome(), Name) != OwnerNemo {
		t.Fatal("force did not install nemo's entry")
	}
	// The other entry's own alias still names it, also where tic made the
	// alias a symbolic link to the file that was replaced.
	if dirOwner(e.TerminfoHome(), "rex") != OwnerOther {
		t.Error("the other entry's rex alias now leads to nemo's entry")
	}
	if d := Decide(e); d.Term != Name {
		t.Errorf("after force: %+v", d)
	}
	if res, err = Setup(e, SetupOptions{}); err != nil || res.Entry.Status != StAlreadyInstalled || res.Entry.Saved != nil {
		t.Fatalf("setup after force: %v %+v", err, res.Entry)
	}

	// remove puts the saved entry back.
	res, err = Remove(e, true)
	if err != nil || res.Original == nil || res.Original.Status != StRestored || len(res.Original.Restored) != len(other) {
		t.Fatalf("remove dry run: %v %+v", err, res.Original)
	}
	if dirOwner(e.TerminfoHome(), Name) != OwnerNemo {
		t.Fatal("dry run restored")
	}
	res, err = Remove(e, false)
	if err != nil || res.Original == nil || res.Original.Status != StRestored {
		t.Fatalf("remove: %v %+v", err, res.Original)
	}
	unchanged("remove")
	// nemo's files in a layout the other entry did not use are gone too.
	for _, p := range entryPaths(e.TerminfoHome(), Name) {
		if fileOwner(p) == OwnerNemo {
			t.Errorf("%s is still nemo's after remove", p)
		}
		if _, ok := other[p]; !ok && fileOwner(p) == OwnerNone && !contains(res.Original.Deleted, p) {
			t.Errorf("%s deleted but not reported", p)
		}
	}
	for p := range other {
		if _, err := os.Lstat(p + ".orig"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s.orig still there", p)
		}
	}
	if d := Decide(e); d.Term != Fallback {
		t.Errorf("after remove: %+v", d)
	}
	if res, _ = Remove(e, false); res.Original != nil {
		t.Errorf("nothing left to restore: %+v", res.Original)
	}

	// A saved copy is not put back over an entry someone reinstalled since,
	// and is never overwritten by a second --force.
	if _, err := Setup(e, SetupOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	other = installOther(t, e)
	if _, err := Setup(e, SetupOptions{Force: true}); err == nil || !strings.Contains(err.Error(), "saved copy") {
		t.Fatalf("force over an existing copy: %v", err)
	}
	unchanged("refused force")
	res, err = Remove(e, false)
	if err != nil || res.Original == nil || res.Original.Status != StAbsent || len(res.Original.Left) != len(other) {
		t.Fatalf("remove over a reinstalled entry: %v %+v", err, res.Original)
	}
	unchanged("remove over a reinstalled entry")
}

// covers: TI-GUARD-004
func TestSSHTimeout(t *testing.T) {
	e := testEnv(t)
	put(t, filepath.Join(e.TerminfoHome(), "x", Name), synthEntry(Name+"|test", map[string]string{MarkerCap: Revision}))
	// An ssh whose configuration runs a slow command, which also keeps
	// ssh's output open.
	script := "#!/bin/sh\nif [ \"$1\" = -V ]; then echo OpenSSH_9.9p1 >&2; exit 0; fi\n/bin/sleep 5\necho 'setenv TERM=xterm-256color'\n"
	if err := os.WriteFile(filepath.Join(bin(e), "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if DefaultSSHTimeout != 2*time.Second {
		t.Errorf("ssh timeout is %v, want 2s", DefaultSSHTimeout)
	}
	SSHTimeout = time.Second
	start := time.Now()
	r := Auto(e)
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("took %v", took)
	}
	if r.Term != Fallback || !r.TimedOut || !r.SSH.TimedOut || !strings.Contains(r.Reason, "did not answer") {
		t.Fatalf("%+v", r)
	}
	if d := Decide(e); !d.TimedOut || d.Term != Fallback {
		t.Errorf("decide: %+v", d)
	}
	if rep := Status(e); !rep.SSHTimedOut || !strings.HasPrefix(rep.Conclusion, "Not ready: ssh -") {
		t.Errorf("status: %+v", rep)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestSSHTimeoutEnv(t *testing.T) {
	for in, want := range map[string]time.Duration{"": DefaultSSHTimeout, "30s": 30 * time.Second, "bogus": DefaultSSHTimeout, "-1s": DefaultSSHTimeout, "0": DefaultSSHTimeout} {
		if got := sshTimeout(in); got != want {
			t.Errorf("sshTimeout(%q) = %v, want %v", in, got, want)
		}
	}
}
