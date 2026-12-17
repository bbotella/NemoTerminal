// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testEnv is an Env on a fresh temporary home directory, whose PATH holds
// only what the test puts there. Nothing outside the temporary directories
// is ever written.
func testEnv(t *testing.T) Env {
	t.Helper()
	home := t.TempDir()
	if real, _ := os.UserHomeDir(); home == real || !strings.HasPrefix(home, os.TempDir()) {
		t.Fatalf("refusing to use %s as a test home", home)
	}
	// Real ssh runs can be slow on a loaded machine; TestSSHTimeout sets its
	// own limit.
	SSHTimeout = 30 * time.Second
	t.Cleanup(func() { SSHTimeout = DefaultSSHTimeout })
	return Env{
		Home:      home,
		ConfigDir: filepath.Join(home, ".config", "nemo"),
		Path:      t.TempDir(),
		Environ:   []string{"LANG=C"},
	}
}

func bin(e Env) string { return filepath.SplitList(e.Path)[0] }

// withTic links the system's tic into the Env's PATH, or skips.
func withTic(t *testing.T, e Env) {
	t.Helper()
	tic, err := exec.LookPath("tic")
	if err != nil {
		t.Skip("no tic here")
	}
	if err := os.Symlink(tic, filepath.Join(bin(e), "tic")); err != nil {
		t.Fatal(err)
	}
}

// withSSH puts an ssh on the Env's PATH that reads the test home's
// ~/.ssh/config instead of the account's (ssh takes its configuration
// from the password database, not from $HOME), or skips.
func withSSH(t *testing.T, e Env) {
	t.Helper()
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh here")
	}
	script := "#!/bin/sh\nc=\"$HOME/.ssh/config\"\n[ -f \"$c\" ] || c=/dev/null\nexec " + ssh + " -F \"$c\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin(e), "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeSSH puts an ssh on PATH that reports version and resolves nothing.
func fakeSSH(t *testing.T, e Env, version string) {
	t.Helper()
	script := "#!/bin/sh\nif [ \"$1\" = -V ]; then echo '" + version + "' >&2; exit 0; fi\necho 'user nobody'\n"
	if err := os.WriteFile(filepath.Join(bin(e), "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

func listFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// covers: TI-FIND-001
func TestFindEntry(t *testing.T) {
	e := testEnv(t)
	sys := t.TempDir()
	extra := t.TempDir()
	e.SystemDirs = []string{sys}
	e.TerminfoDirs = []string{extra}
	want := []string{filepath.Join(e.Home, ".terminfo"), extra, sys}
	if got := e.SearchDirs(); strings.Join(got, ":") != strings.Join(want, ":") {
		t.Fatalf("search dirs = %v, want %v", got, want)
	}
	if e.FindEntry() != "" {
		t.Fatal("found an entry in empty directories")
	}
	put := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A directory with the entry's name is not the entry.
	if err := os.MkdirAll(filepath.Join(sys, "x", Name), 0o755); err != nil {
		t.Fatal(err)
	}
	if e.FindEntry() != "" {
		t.Fatal("a directory counted as the entry")
	}
	put(filepath.Join(sys, "78", Name))
	if got := e.FindEntry(); got != filepath.Join(sys, "78", Name) {
		t.Fatalf("hex layout: %q", got)
	}
	put(filepath.Join(extra, "x", Name))
	if got := e.FindEntry(); got != filepath.Join(extra, "x", Name) {
		t.Fatalf("TERMINFO_DIRS before system dirs: %q", got)
	}
	put(filepath.Join(e.Home, ".terminfo", "x", Name))
	if got := e.FindEntry(); got != filepath.Join(e.Home, ".terminfo", "x", Name) {
		t.Fatalf("~/.terminfo first: %q", got)
	}
}

// covers: TI-PICK-001, TI-PICK-003
func TestFromOS(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TERMINFO_DIRS", "/a::/b")
	t.Setenv("NEMO_TERM", "")
	t.Setenv("REX_TERM", "screen")
	e := FromOS()
	if e.Home != home || e.ConfigDir != filepath.Join(home, ".config", "nemo") {
		t.Errorf("home %q config %q", e.Home, e.ConfigDir)
	}
	if strings.Join(e.TerminfoDirs, ",") != "/a,/b" {
		t.Errorf("TERMINFO_DIRS = %q", e.TerminfoDirs)
	}
	if e.Mode != "screen" || e.ModeVar != "REX_TERM" {
		t.Errorf("mode %q from %q", e.Mode, e.ModeVar)
	}
	t.Setenv("NEMO_TERM", "tmux-256color")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	e = FromOS()
	if e.Mode != "tmux-256color" || e.ModeVar != "NEMO_TERM" {
		t.Errorf("NEMO_TERM must win: %q from %q", e.Mode, e.ModeVar)
	}
	if e.GuardPath() != filepath.Join(home, "xdg", "nemo", "ssh_config") {
		t.Errorf("guard path %q", e.GuardPath())
	}
}

// covers: TI-PICK-001
func TestDecide(t *testing.T) {
	e := testEnv(t)
	if d := Decide(e); d.Term != Fallback {
		t.Fatalf("no entry: %+v", d)
	}
	for _, m := range []string{"screen-256color", "no-such-entry", "xterm-256color"} {
		e.Mode, e.ModeVar = m, "REX_TERM"
		if d := Decide(e); d.Term != m || !strings.Contains(d.Reason, "REX_TERM") {
			t.Errorf("mode %q: %+v", m, d)
		}
	}
	e.Mode = "auto"
	if d := Decide(e); d.Term != Fallback {
		t.Errorf("auto without entry: %+v", d)
	}
	p := filepath.Join(e.Home, ".terminfo", "x", Name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, synthEntry(Name+"|test", map[string]string{MarkerCap: Revision}), 0o644); err != nil {
		t.Fatal(err)
	}
	// Entry, but no ssh client at all.
	if r := Auto(e); r.Term != Name || r.SSH.Guard != GuardNoClient {
		t.Errorf("entry without ssh: %+v", r)
	}
	// Entry and an ssh that would pass TERM on.
	fakeSSH(t, e, "OpenSSH_9.9p1, LibreSSL 3.3.6")
	if r := Auto(e); r.Term != Fallback || r.SSH.Guard != GuardAbsent {
		t.Errorf("entry with an unguarded ssh: %+v", r)
	}
}

// covers: TI-GUARD-003
func TestSSHVersions(t *testing.T) {
	for v, ok := range map[string]bool{
		"OpenSSH_7.4p1, OpenSSL 1.0.2k-fips": false,
		"OpenSSH_7.8p1":                      true,
		"OpenSSH_8.0p1 Ubuntu":               true,
		"OpenSSH_10.3p1, LibreSSL 3.3.6":     true,
		"OpenSSH_6.9":                        false,
		"Dropbear":                           true,
	} {
		if setEnvSupported(v) != ok {
			t.Errorf("%q: %v", v, !ok)
		}
	}
	for out, ok := range map[string]bool{
		"user x\nsetenv TERM=xterm-256color\n":       true,
		"setenv FOO=1 TERM=xterm-256color\n":         true,
		"setenv TERM=xterm-rex\n":                    false,
		"sendenv TERM\n":                             false,
		"SetEnv TERM=xterm-256color\n":               true,
		"setenv FOO=1\nsetenv TERM=xterm-256color\n": true,
	} {
		if downgrades([]byte(out)) != ok {
			t.Errorf("%q: %v", out, !ok)
		}
	}
}

// covers: TI-SETUP-001, TI-SETUP-002, TI-SETUP-003, TI-SETUP-004, TI-REMOVE-001, TI-GUARD-001, TI-GUARD-003
func TestSetupAndRemove(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	orig := "Host foo\n  User bar\n\nHost *\n  ServerAliveInterval 30\n"
	if err := os.MkdirAll(filepath.Join(e.Home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.SSHConfigPath(), []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}

	// A dry run writes nothing.
	res, err := Setup(e, SetupOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Entry.Status != StWouldInstall || res.Guard.Status != StWritten || res.Include.Status != StAdded || res.Verification != nil {
		t.Fatalf("dry run: %+v %+v %+v %+v", res, res.Entry, res.Guard, res.Include)
	}
	if got := listFiles(t, e.Home); strings.Join(got, ",") != ".ssh/config" || read(t, e.SSHConfigPath()) != orig {
		t.Fatalf("dry run wrote %v", got)
	}

	res, err = Setup(e, SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.Status != StInstalled || res.Guard.Status != StWritten || res.Include.Status != StAdded {
		t.Fatalf("setup: %+v %+v %+v", res.Entry, res.Guard, res.Include)
	}
	if v := res.Verification; v == nil || !v.DowngradeInEffect || !v.SSHSupportsSetenv || !strings.HasPrefix(v.SSHVersion, "OpenSSH") {
		t.Fatalf("verification: %+v", res.Verification)
	}
	for _, rel := range []string{"x/xterm-rex", "78/xterm-rex", "n/nemo", "6e/nemo"} {
		p := filepath.Join(e.TerminfoHome(), rel)
		if mode(t, p) != 0o644 {
			t.Errorf("%s mode %v", rel, mode(t, p))
		}
	}
	if mode(t, filepath.Join(e.TerminfoHome(), "x")) != 0o755 {
		t.Error("entry directory is not 0755")
	}
	cfg := read(t, e.SSHConfigPath())
	wantCfg := CommentLine + "\n" + `Include "` + e.GuardPath() + `"` + "\n" + orig
	if cfg != wantCfg {
		t.Fatalf("ssh config:\n%s", cfg)
	}
	if mode(t, e.SSHConfigPath()) != 0o640 {
		t.Errorf("ssh config mode changed to %v", mode(t, e.SSHConfigPath()))
	}
	guard := read(t, e.GuardPath())
	if !strings.Contains(guard, "Match "+guardMatch+"\n    SetEnv TERM=xterm-256color\n") || !strings.HasPrefix(guard, "# ") {
		t.Fatalf("guard:\n%s", guard)
	}
	if e.GuardFileState() != "current" || e.IncludeState() != StAlreadyFirst {
		t.Errorf("states %s %s", e.GuardFileState(), e.IncludeState())
	}
	if d := Decide(e); d.Term != Name {
		t.Errorf("after setup: %+v", d)
	}
	// Outside a pane using the entry, the guard changes nothing.
	ssh := filepath.Join(bin(e), "ssh")
	cmd := exec.Command(ssh, "-G", "--", probeHost)
	cmd.Env = []string{"HOME=" + e.Home, "TERM=xterm-256color", "PATH=" + e.Path}
	if out, err := cmd.Output(); err != nil || downgrades(out) {
		t.Errorf("guard matched outside an xterm-rex pane (%v)", err)
	}

	// Setup is idempotent.
	res, err = Setup(e, SetupOptions{})
	if err != nil || res.Entry.Status != StAlreadyInstalled || res.Guard.Status != StAlreadyCurrent || res.Include.Status != StAlreadyFirst {
		t.Fatalf("second setup: %v %+v %+v %+v", err, res.Entry, res.Guard, res.Include)
	}

	// An edited guard is stale and rewritten.
	if err := os.WriteFile(e.GuardPath(), []byte(guard+"# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e.GuardFileState() != "stale" {
		t.Error("edited guard not stale")
	}
	if res, _ = Setup(e, SetupOptions{}); res.Guard.Status != StWritten {
		t.Errorf("stale guard: %+v", res.Guard)
	}

	// Remove: a dry run first.
	res, err = Remove(e, true)
	if err != nil || res.Guard.Status != StRemoved || res.Include.Status != StRemoved || read(t, e.SSHConfigPath()) != wantCfg {
		t.Fatalf("remove dry run: %v %+v %+v", err, res.Guard, res.Include)
	}
	res, err = Remove(e, false)
	if err != nil || res.Guard.Status != StRemoved || res.Include.Status != StRemoved || res.Entry != nil {
		t.Fatalf("remove: %v %+v %+v", err, res.Guard, res.Include)
	}
	if got := read(t, e.SSHConfigPath()); got != orig {
		t.Errorf("ssh config after remove:\n%s", got)
	}
	if _, err := os.Stat(e.GuardPath()); !errors.Is(err, os.ErrNotExist) {
		t.Error("guard still there")
	}
	if e.FindEntry() == "" {
		t.Error("remove deleted the entry")
	}
	if d := Decide(e); d.Term != Fallback {
		t.Errorf("after remove: %+v", d)
	}
	res, err = Remove(e, false)
	if err != nil || res.Guard.Status != StAbsent || res.Include.Status != StAbsent {
		t.Fatalf("second remove: %v %+v %+v", err, res.Guard, res.Include)
	}
}

// covers: TI-SETUP-003, TI-REMOVE-001
func TestSetupWithoutSSHConfig(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	if _, err := Setup(e, SetupOptions{}); err != nil {
		t.Fatal(err)
	}
	if mode(t, filepath.Join(e.Home, ".ssh")) != 0o700 || mode(t, e.SSHConfigPath()) != 0o600 {
		t.Errorf("modes %v %v", mode(t, filepath.Join(e.Home, ".ssh")), mode(t, e.SSHConfigPath()))
	}
	if _, err := Remove(e, false); err != nil {
		t.Fatal(err)
	}
	// The emptied file stays.
	if got := read(t, e.SSHConfigPath()); got != "" {
		t.Errorf("config after remove: %q", got)
	}
}

// covers: TI-SETUP-003, TI-SETUP-004, TI-STATUS-002
func TestSetupIncludeNotFirst(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	if err := os.MkdirAll(filepath.Join(e.Home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "SetEnv TERM=vt100\n" + CommentLine + "\n" + e.IncludeLine() + "\n"
	if err := os.WriteFile(e.SSHConfigPath(), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Setup(e, SetupOptions{})
	var se *SetupError
	if !errors.As(err, &se) || !strings.Contains(err.Error(), "SetEnv") {
		t.Fatalf("want a failed check, got %v", err)
	}
	if res.Include.Status != StNotFirst || res.Verification == nil || res.Verification.DowngradeInEffect {
		t.Fatalf("%+v %+v", res.Include, res.Verification)
	}
	if read(t, e.SSHConfigPath()) != cfg {
		t.Error("setup moved the Include line")
	}
	r := Status(e)
	if r.IncludeLine != StNotFirst || r.DowngradeInEffect || !r.GuardWorksAlone || r.Term != Fallback || r.Fix == "" {
		t.Errorf("status: %+v", r)
	}
}

// covers: TI-SETUP-003
func TestSetupThroughSymlink(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	real := filepath.Join(e.Home, "dotfiles", "ssh_config")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("Host a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.Home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, e.SSHConfigPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := Setup(e, SetupOptions{}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(e.SSHConfigPath()); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symbolic link was replaced")
	}
	if !strings.HasSuffix(read(t, real), "\nHost a\n") || !strings.Contains(read(t, real), e.IncludeLine()) {
		t.Errorf("target: %q", read(t, real))
	}
	if _, err := Remove(e, false); err != nil {
		t.Fatal(err)
	}
	if read(t, real) != "Host a\n" {
		t.Errorf("target after remove: %q", read(t, real))
	}
}

// covers: TI-SETUP-004
func TestSetupOldSSH(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	fakeSSH(t, e, "OpenSSH_7.4p1, OpenSSL 1.0.2k-fips")
	res, err := Setup(e, SetupOptions{})
	if err == nil || !strings.Contains(err.Error(), "7.8") {
		t.Fatalf("want an old-ssh failure, got %v", err)
	}
	if res.Entry == nil || res.Entry.Status != StInstalled || res.Guard != nil {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(e.GuardPath()); err == nil {
		t.Error("guard written for an old ssh")
	}
}

// covers: TI-SETUP-004, TI-PICK-001
func TestSetupWithoutSSHClient(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	res, err := Setup(e, SetupOptions{})
	if err != nil || !res.Verification.DowngradeInEffect {
		t.Fatalf("%v %+v", err, res.Verification)
	}
	if d := Decide(e); d.Term != Name {
		t.Errorf("%+v", d)
	}
}

// covers: TI-SETUP-004, TI-SETUP-001
func TestSetupEntryOnly(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	fakeSSH(t, e, "OpenSSH_9.9p1")
	res, err := Setup(e, SetupOptions{EntryOnly: true})
	if err != nil || res.Entry.Status != StInstalled || res.Guard != nil || res.Include != nil || res.Verification != nil {
		t.Fatalf("%v %+v", err, res)
	}
	if got := listFiles(t, e.Home); len(got) != 4 {
		t.Errorf("files %v", got)
	}
	if d := Decide(e); d.Term != Fallback {
		t.Errorf("entry alone must not claim the name: %+v", d)
	}
}

// covers: TI-SETUP-002
func TestSetupWithoutTic(t *testing.T) {
	e := testEnv(t)
	_, err := Setup(e, SetupOptions{})
	if !errors.Is(err, ErrNoTic) {
		t.Fatalf("got %v", err)
	}
	if got := listFiles(t, e.Home); len(got) != 0 {
		t.Errorf("wrote %v", got)
	}
}

// covers: TI-GUARD-002
func TestGuardHosts(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	if err := os.MkdirAll(e.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	list := "# hosts with the entry\nbox.example\n\n  Other.Host  \nbad host\nx,y\n*\n"
	if err := os.WriteFile(e.HostsPath(), []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.Hosts(), ","); got != "box.example,Other.Host" {
		t.Fatalf("hosts %q", got)
	}
	if _, err := Setup(e, SetupOptions{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, e.GuardPath()), "Match host !box.example,!Other.Host,* "+guardMatch) {
		t.Fatalf("guard:\n%s", read(t, e.GuardPath()))
	}
	ssh := filepath.Join(bin(e), "ssh")
	for host, down := range map[string]bool{"box.example": false, "other.host": false, "elsewhere.example": true} {
		cmd := exec.Command(ssh, "-G", "--", host)
		cmd.Env = []string{"HOME=" + e.Home, "TERM=" + Name, "PATH=" + e.Path}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if downgrades(out) != down {
			t.Errorf("%s: downgrade %v", host, !down)
		}
	}
	if r := Status(e); len(r.Hosts) != 2 {
		t.Errorf("status hosts %v", r.Hosts)
	}
}

// covers: TI-STATUS-002
func TestStatusReport(t *testing.T) {
	e := testEnv(t)
	withTic(t, e)
	withSSH(t, e)
	r := Status(e)
	if r.Term != Fallback || r.Entry != "" || len(r.Searched) == 0 || r.GuardFileState != "missing" ||
		r.IncludeLine != "missing" || r.Hosts != nil || r.DowngradeInEffect || r.Fix != "nemo terminfo setup" ||
		!strings.HasPrefix(r.Conclusion, "Not ready") || r.SSHClient == "" || r.Guard != GuardAbsent {
		t.Fatalf("before setup: %+v", r)
	}
	if _, err := Setup(e, SetupOptions{}); err != nil {
		t.Fatal(err)
	}
	r = Status(e)
	if r.Term != Name || r.AutoTerm != Name || r.Guard != GuardActive || !r.DowngradeInEffect ||
		r.GuardFileState != "current" || r.IncludeLine != StAlreadyFirst || r.Fix != "" || !strings.HasPrefix(r.Conclusion, "Ready") {
		t.Fatalf("after setup: %+v", r)
	}
	e.Mode, e.ModeVar = "xterm-256color", "NEMO_TERM"
	r = Status(e)
	if r.Term != Fallback || r.AutoTerm != Name || r.Mode != "xterm-256color" || !strings.Contains(r.Conclusion, "NEMO_TERM") {
		t.Fatalf("with an override: %+v", r)
	}
}
