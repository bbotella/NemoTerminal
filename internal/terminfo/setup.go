// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Step states written by setup and remove (TI-SETUP-001, TI-REMOVE-001).
// They are the reference's words, so scripts can read either program.
const (
	StWouldInstall     = "would install"
	StInstalled        = "installed"
	StAlreadyInstalled = "already installed"
	StOtherKept        = "other entry kept" // nemo-choice: another program's xterm-rex stays (TI-SETUP-005)
	StWritten          = "written"
	StAlreadyCurrent   = "already current"
	StAdded            = "added"
	StAlreadyFirst     = "already first"
	StNotFirst         = "not first"
	StRemoved          = "removed"
	StAbsent           = "absent"
	StRestored         = "restored" // nemo-choice: remove put a saved entry back (TI-REMOVE-002)
)

// EntryStep reports the terminfo entry.
type EntryStep struct {
	Directory string `json:"directory"`
	Status    string `json:"status"`
	// Kept lists files of another program's entry that setup left in
	// place; Saved lists the copies --force made of such files before
	// replacing them (TI-SETUP-005).
	Kept  []string `json:"kept,omitempty"`
	Saved []string `json:"saved,omitempty"`
}

// OriginalStep reports what remove did with the copies setup --force
// saved (TI-REMOVE-002).
type OriginalStep struct {
	Status string `json:"status"` // StRestored, or StAbsent when none was put back
	// Restored lists the entry files put back from FILE.orig; Left lists
	// copies left alone because the file was replaced by another program
	// since.
	Restored []string `json:"restored,omitempty"`
	Left     []string `json:"left,omitempty"`
	// Deleted lists nemo's files removed from a layout directory that held
	// no saved copy.
	Deleted []string `json:"deleted,omitempty"`
}

// GuardStep reports the guard file.
type GuardStep struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// IncludeStep reports the Include line in ~/.ssh/config.
type IncludeStep struct {
	ConfigFile  string `json:"config_file"`
	Status      string `json:"status"`
	CommentLine string `json:"comment_line"`
	IncludeLine string `json:"include_line"`
}

// Verification is setup's final question to ssh, asked after writing.
type Verification struct {
	DowngradeInEffect bool   `json:"downgrade_in_effect"`
	SSHVersion        string `json:"ssh_version"`
	SSHSupportsSetenv bool   `json:"ssh_supports_setenv"`
	Message           string `json:"message"`
}

// Result is what setup or remove did; its JSON is the --json output.
type Result struct {
	DryRun       bool          `json:"dry_run"`
	Entry        *EntryStep    `json:"entry,omitempty"`
	Guard        *GuardStep    `json:"guard,omitempty"`
	Include      *IncludeStep  `json:"include,omitempty"`
	Verification *Verification `json:"verification,omitempty"`
	Original     *OriginalStep `json:"original,omitempty"`
}

// SetupOptions select what setup does.
type SetupOptions struct {
	EntryOnly bool // install the entry and leave ssh alone
	DryRun    bool // write nothing
	Force     bool // replace another program's entry, keeping a copy (TI-SETUP-005)
}

// ErrNoTic is returned when no tic program can compile the entry.
var ErrNoTic = errors.New("tic, the terminfo compiler from ncurses, is not on PATH; install it (the ncurses package) and run the command again, or pipe \"nemo terminfo show\" into \"tic -x -\" on a machine that has it")

// SetupError is a failure after some steps have been done; Result holds
// them.
type SetupError struct {
	Result *Result
	Err    error
}

func (e *SetupError) Error() string { return e.Err.Error() }
func (e *SetupError) Unwrap() error { return e.Err }

// CommentLine is the line written above the Include line.
const CommentLine = `# nemo terminfo setup: hides TERM=` + Name + ` from hosts without the entry; "nemo terminfo remove" undoes it.`

// IncludeLine is the ssh configuration line that reads the guard.
func (e Env) IncludeLine() string { return `Include "` + e.GuardPath() + `"` }

// Setup installs the entry and, unless EntryOnly, writes the guard plus the Include
// line, then checks what ssh does (TI-SETUP-001..004).
func Setup(e Env, o SetupOptions) (*Result, error) {
	res := &Result{DryRun: o.DryRun}
	step, err := installEntry(e, o.DryRun, o.Force)
	if err != nil {
		return res, err
	}
	res.Entry = step
	if o.EntryOnly {
		return res, nil
	}
	ssh := e.lookPath("ssh")
	version := ""
	if ssh != "" {
		_, verr, _ := e.run(SSHTimeout, ssh, []string{"-V"})
		version = strings.TrimSpace(firstLine(string(verr)))
		if !setEnvSupported(version) {
			return res, &SetupError{res, fmt.Errorf("%s is older than OpenSSH 7.8 and refuses any configuration with SetEnv, so only the entry was installed and new panes keep %s", version, Fallback)}
		}
	}
	if res.Guard, err = writeGuard(e, o.DryRun); err != nil {
		return res, &SetupError{res, err}
	}
	if res.Include, err = addInclude(e, o.DryRun); err != nil {
		return res, &SetupError{res, err}
	}
	if o.DryRun {
		return res, nil
	}
	v := &Verification{SSHVersion: version, SSHSupportsSetenv: true}
	res.Verification = v
	if ssh == "" {
		v.DowngradeInEffect = true
		v.Message = "no ssh client on PATH: " + Name + " cannot reach another host"
		return res, nil
	}
	state, detail, timedOut := e.probe(nil)
	v.DowngradeInEffect = state == GuardActive
	if v.DowngradeInEffect {
		v.Message = "checked: hosts without the entry are told " + Fallback
		return res, nil
	}
	if timedOut {
		v.Message = detail
		return res, &SetupError{res, errors.New(detail + ", so the guard could not be checked; a slow Match exec command in the ssh configuration is the usual cause")}
	}
	v.Message = "ssh would still send " + Name + " to hosts lacking it"
	return res, &SetupError{res, errors.New("ssh would still send " + Name + " to hosts lacking it. Most often a SetEnv of your own is read before the Include line, and ssh uses the first value it reads")}
}

// compile runs tic on the source and returns the compiled files by name.
func compile(e Env) (map[string][]byte, error) {
	tic := e.lookPath("tic")
	if tic == "" {
		return nil, ErrNoTic
	}
	dir, err := os.MkdirTemp("", "nemo-tic-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "xterm-rex.ti")
	if err := os.WriteFile(src, []byte(source), 0o600); err != nil {
		return nil, err
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		return nil, err
	}
	// TERMINFO is cleared so that tic writes only to -o.
	if _, stderr, err := e.run(ticTimeout, tic, []string{"-x", "-o", out, src}, "TERMINFO="); err != nil {
		return nil, fmt.Errorf("tic failed: %v: %s", err, strings.TrimSpace(string(stderr)))
	}
	files := map[string][]byte{}
	err = filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[d.Name()] = b
		return nil
	})
	if err == nil && files[Name] == nil {
		err = errors.New("tic did not produce " + Name)
	}
	return files, err
}

// installEntry puts every compiled name under ~/.terminfo, in both the
// letter and the hex directory layout (TI-SETUP-002). A name whose files
// hold another program's entry is left alone unless force is set; then each
// such file is first copied to FILE.orig (TI-SETUP-005).
func installEntry(e Env, dryRun, force bool) (*EntryStep, error) {
	files, err := compile(e)
	if err != nil {
		return nil, err
	}
	step := &EntryStep{Directory: e.TerminfoHome()}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	type target struct {
		path   string
		data   []byte
		backup bool
	}
	var todo []target
	var links []string // the other entry's alias links to a file being replaced
	for _, n := range names {
		paths := entryPaths(e.TerminfoHome(), n)
		var other []string
		for _, p := range paths {
			if fileOwner(p) == OwnerOther {
				other = append(other, p)
			}
		}
		if len(other) > 0 && !force {
			step.Kept = append(step.Kept, other...)
			continue
		}
		for _, p := range paths {
			if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, files[n]) {
				continue
			}
			t := target{path: p, data: files[n], backup: fileOwner(p) == OwnerOther}
			if t.backup {
				if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
					return nil, fmt.Errorf("%s is not a regular file; move it away and run setup again", p)
				}
				if _, err := os.Lstat(p + origSuffix); err == nil {
					return nil, fmt.Errorf("%s would replace another program's entry, but %s already holds a saved copy; move one of them away and run setup again", p, p+origSuffix)
				}
				step.Saved = append(step.Saved, p+origSuffix)
				links = append(links, aliasLinks(e, p, files)...)
			}
			todo = append(todo, t)
		}
	}
	switch {
	case len(todo) == 0 && len(step.Kept) > 0:
		step.Status = StOtherKept
		return step, nil
	case len(todo) == 0:
		step.Status = StAlreadyInstalled
		return step, nil
	case dryRun:
		step.Status = StWouldInstall
		if len(step.Kept) > 0 {
			step.Status = StOtherKept
		}
		return step, nil
	}
	// An alias of the other entry that is a symbolic link to a file about
	// to be replaced (ncurses 6.x links aliases) becomes a copy, so that it
	// keeps naming that entry.
	for _, l := range links {
		b, err := os.ReadFile(l)
		if err != nil {
			return nil, err
		}
		if err := writeAtomic(l, b, 0o644); err != nil {
			return nil, err
		}
	}
	for _, t := range todo {
		if err := os.MkdirAll(filepath.Dir(t.path), 0o755); err != nil {
			return nil, err
		}
		if t.backup {
			old, err := os.ReadFile(t.path)
			if err != nil {
				return nil, err
			}
			if err := writeAtomic(t.path+origSuffix, old, 0o644); err != nil {
				return nil, err
			}
		}
		if err := writeAtomic(t.path, t.data, 0o644); err != nil {
			return nil, err
		}
	}
	step.Status = StInstalled
	if len(step.Kept) > 0 {
		step.Status = StOtherKept
	}
	return step, nil
}

// aliasLinks lists the symbolic links under ~/.terminfo, named after the
// other names of the entry in p, that lead to p; nemo's own names (in
// files) are left out.
func aliasLinks(e Env, p string, files map[string][]byte) []string {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil
	}
	var out []string
	for _, n := range compiledNames(b) {
		if _, ours := files[n]; ours || n == "" || strings.ContainsAny(n, "/\\") {
			continue
		}
		for _, l := range entryPaths(e.TerminfoHome(), n) {
			st, err := os.Lstat(l)
			if err != nil || st.Mode()&fs.ModeSymlink == 0 {
				continue
			}
			if r, err := filepath.EvalSymlinks(l); err == nil && r == target {
				out = append(out, l)
			}
		}
	}
	return out
}

// origSuffix names the copy setup --force keeps of another program's entry.
const origSuffix = ".orig"

// restoreOriginals puts back the entry files setup --force saved, where the
// file in place is still nemo's or gone, and deletes nemo's file of the same
// name in a layout directory that had none, so that both layouts lead to
// the restored entry (TI-REMOVE-002).
func restoreOriginals(e Env, dryRun bool) (*OriginalStep, error) {
	step := &OriginalStep{Status: StAbsent}
	for _, n := range entryNames() {
		paths := entryPaths(e.TerminfoHome(), n)
		saved := map[string]bool{}
		restored := false
		for _, p := range paths {
			if st, err := os.Lstat(p + origSuffix); err != nil || !st.Mode().IsRegular() {
				continue
			}
			saved[p] = true
			if fileOwner(p) == OwnerOther {
				step.Left = append(step.Left, p+origSuffix)
				continue
			}
			if !dryRun {
				if err := os.Rename(p+origSuffix, p); err != nil {
					return step, err
				}
			}
			step.Restored = append(step.Restored, p)
			restored = true
		}
		if !restored {
			continue
		}
		for _, p := range paths {
			if saved[p] || fileOwner(p) != OwnerNemo {
				continue
			}
			if !dryRun {
				if err := os.Remove(p); err != nil {
					return step, err
				}
			}
			step.Deleted = append(step.Deleted, p)
		}
	}
	if len(step.Restored) > 0 {
		step.Status = StRestored
	}
	if len(step.Restored) == 0 && len(step.Left) == 0 {
		return nil, nil
	}
	return step, nil
}

func writeGuard(e Env, dryRun bool) (*GuardStep, error) {
	step := &GuardStep{Path: e.GuardPath()}
	want := e.GuardText(e.Hosts())
	if old, err := os.ReadFile(step.Path); err == nil && string(old) == want {
		step.Status = StAlreadyCurrent
		return step, nil
	}
	step.Status = StWritten
	if dryRun {
		return step, nil
	}
	if err := os.MkdirAll(filepath.Dir(step.Path), 0o755); err != nil {
		return nil, err
	}
	return step, writeAtomic(step.Path, []byte(want), 0o644)
}

// GuardFileState is "missing", "current" or "stale" (TI-STATUS-002).
func (e Env) GuardFileState() string {
	old, err := os.ReadFile(e.GuardPath())
	switch {
	case err != nil:
		return "missing"
	case string(old) == e.GuardText(e.Hosts()):
		return "current"
	}
	return "stale"
}

// IncludeState is "missing", "already first" or "not first": where the
// Include line of the guard sits in ~/.ssh/config.
func (e Env) IncludeState() string {
	b, err := os.ReadFile(e.SSHConfigPath())
	if err != nil {
		return "missing"
	}
	inc := e.IncludeLine()
	first := true
	for _, l := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(l)
		if t == inc {
			if first {
				return StAlreadyFirst
			}
			return StNotFirst
		}
		if t != "" && !strings.HasPrefix(t, "#") {
			first = false
		}
	}
	return "missing"
}

// configTarget resolves ~/.ssh/config through a symbolic link, so that a
// managed file is edited where it lives rather than replaced.
func configTarget(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func addInclude(e Env, dryRun bool) (*IncludeStep, error) {
	step := &IncludeStep{ConfigFile: e.SSHConfigPath(), CommentLine: CommentLine, IncludeLine: e.IncludeLine()}
	switch e.IncludeState() {
	case StAlreadyFirst:
		step.Status = StAlreadyFirst
		return step, nil
	case StNotFirst:
		step.Status = StNotFirst
		return step, nil
	}
	step.Status = StAdded
	if dryRun {
		return step, nil
	}
	path := configTarget(step.ConfigFile)
	old, err := os.ReadFile(path)
	mode := fs.FileMode(0o600)
	if err == nil {
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	content := CommentLine + "\n" + step.IncludeLine + "\n" + string(old)
	return step, writeAtomic(path, []byte(content), mode)
}

// Remove takes the Include line and the guard away and leaves nemo's entry
// (TI-REMOVE-001), except where setup --force saved another program's
// entry: that one is put back (TI-REMOVE-002).
func Remove(e Env, dryRun bool) (*Result, error) {
	res := &Result{DryRun: dryRun}
	res.Guard = &GuardStep{Path: e.GuardPath(), Status: StAbsent}
	res.Include = &IncludeStep{ConfigFile: e.SSHConfigPath(), Status: StAbsent, CommentLine: CommentLine, IncludeLine: e.IncludeLine()}
	path := configTarget(e.SSHConfigPath())
	if b, err := os.ReadFile(path); err == nil {
		lines := strings.SplitAfter(string(b), "\n")
		var kept []string
		found := false
		for i, l := range lines {
			t := strings.TrimSpace(l)
			if t == res.Include.IncludeLine {
				found = true
				continue
			}
			// The comment goes with the Include line that follows it.
			if t == CommentLine && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == res.Include.IncludeLine {
				continue
			}
			kept = append(kept, l)
		}
		if found {
			res.Include.Status = StRemoved
			if !dryRun {
				st, err := os.Stat(path)
				if err != nil {
					return res, err
				}
				if err := writeAtomic(path, []byte(strings.Join(kept, "")), st.Mode().Perm()); err != nil {
					return res, err
				}
			}
		}
	}
	if _, err := os.Lstat(res.Guard.Path); err == nil {
		res.Guard.Status = StRemoved
		if !dryRun {
			if err := os.Remove(res.Guard.Path); err != nil {
				return res, err
			}
		}
	}
	var err error
	res.Original, err = restoreOriginals(e, dryRun)
	return res, err
}

// writeAtomic replaces path with data through a temporary file in the same
// directory.
func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".nemo-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, mode)
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		os.Remove(tmp)
	}
	return werr
}
