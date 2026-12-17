// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Restore errors.
var (
	ErrRoot         = errors.New("resume: refusing to resume as root")
	ErrUserMismatch = errors.New("resume: record belongs to another user; discard it")
	ErrCwdMissing   = errors.New("resume: reported cwd no longer exists")
	ErrInFlight     = errors.New("resume: an earlier attempt did not complete; not retrying")
	ErrBadRecord    = errors.New("resume: record has no valid program")
	ErrNotFound     = errors.New("resume: executable not found")
	ErrNoDir        = errors.New("resume: record has no cwd and no fallback directory was given")
)

// RestoreEnv describes the environment a record would be resumed in.
type RestoreEnv struct {
	// UID is the uid nemo runs as now.
	UID int
	// Env is the user's shell environment after its startup files ran.
	Env []string
	// FallbackDir is used when the record has no cwd (OSC7577-RESTORE-003).
	// It must be set for such records: BuildCommand refuses to leave the
	// directory empty, which exec.Cmd would treat as nemo's own cwd.
	FallbackDir string
	// Stat checks a directory; nil means os.Stat.
	Stat func(string) (fs.FileInfo, error)
}

// Command is a ready-to-start restore command. It deliberately has no
// shell-string form (OSC7577-RESTORE-001).
type Command struct {
	// Args is the recorded argv unchanged; Args[0] is the program and the
	// program's argv[0].
	Args []string
	// Dir is the working directory.
	Dir string
	// Env is the pane environment with a fresh token (OSC7577-RESTORE-006).
	Env []string
	// Token is the new pane's token, for verifying its reports.
	Token string
}

// BuildCommand checks the restore rules for rec and returns the command to
// start. It refuses as root and for another user's record
// (OSC7577-RESTORE-004), refuses an in-flight record (OSC7577-RESTORE-005)
// and a reported cwd that is gone (OSC7577-RESTORE-003). A record without a
// cwd needs env.FallbackDir; without one it returns ErrNoDir. The program is not
// resolved here; see LookPath (OSC7577-RESTORE-002).
func BuildCommand(rec Record, env RestoreEnv) (Command, error) {
	if env.UID == 0 {
		return Command{}, ErrRoot
	}
	if rec.UID != env.UID {
		return Command{}, ErrUserMismatch
	}
	if rec.InFlight {
		return Command{}, ErrInFlight
	}
	if len(rec.Argv) == 0 || checkProgram(rec.Argv[0]) != "" {
		return Command{}, ErrBadRecord
	}
	dir := env.FallbackDir
	if rec.Cwd != "" {
		stat := env.Stat
		if stat == nil {
			stat = os.Stat
		}
		fi, err := stat(rec.Cwd)
		if err != nil || !fi.IsDir() {
			return Command{}, ErrCwdMissing
		}
		dir = rec.Cwd
	}
	if dir == "" {
		return Command{}, ErrNoDir
	}
	tok, err := NewToken()
	if err != nil {
		return Command{}, err
	}
	args := make([]string, len(rec.Argv))
	copy(args, rec.Argv)
	return Command{Args: args, Dir: dir, Env: PaneEnv(env.Env, tok), Token: tok}, nil
}

// LookPath resolves a program name for a restore command
// (OSC7577-RESTORE-002). An absolute path is returned unchanged. A bare name
// is searched only in the absolute directories of pathList (a PATH value);
// empty and relative entries are skipped. isExec reports whether a path is
// an executable regular file; nil means a check via os.Stat. Shell aliases,
// functions and builtins are never considered.
func LookPath(name, pathList string, isExec func(string) bool) (string, error) {
	if checkProgram(name) != "" {
		return "", ErrBadRecord
	}
	if isExec == nil {
		isExec = func(p string) bool {
			fi, err := os.Stat(p)
			return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
		}
	}
	if strings.HasPrefix(name, "/") {
		return name, nil
	}
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" || !strings.HasPrefix(dir, "/") {
			continue
		}
		p := filepath.Join(dir, name)
		if isExec(p) {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// Display renders argv for showing to a user (OSC7577-SEC-003): each
// argument is quoted and every non-graphic character, including Unicode
// format characters such as U+202E, is escaped.
func Display(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = strconv.QuoteToGraphic(a)
	}
	return strings.Join(parts, " ")
}
