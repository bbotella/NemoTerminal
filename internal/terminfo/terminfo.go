// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package terminfo holds nemo's own terminfo entry, xterm-rex, and decides
// which TERM a new pane gets (feature 018). It installs the entry under the
// account's ~/.terminfo and keeps an ssh guard so that the name never reaches
// a host that lacks the entry.
//
// Everything here works on an explicit Env, so tests can point it at a
// throwaway home directory.
package terminfo

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
)

// Name is the terminal type nemo claims when it is safe (TI-ENTRY-001).
const Name = "xterm-rex"

// Fallback is the terminal type used everywhere else (TI-PICK-001).
const Fallback = "xterm-256color"

//go:embed xterm-rex.ti
var source string

// Source returns the entry's terminfo source, as `nemo terminfo show` prints
// it (TI-SHOW-001).
func Source() string { return source }

// DefaultSystemDirs are the terminfo directories searched after the
// account's own and $TERMINFO_DIRS (TI-FIND-001).
var DefaultSystemDirs = []string{
	"/etc/terminfo", "/lib/terminfo", "/usr/share/terminfo", "/usr/lib/terminfo", "/usr/local/share/terminfo",
}

// Env is everything the package reads from the environment.
type Env struct {
	// Home is the account's home directory ($HOME).
	Home string
	// ConfigDir is nemo's configuration directory: $XDG_CONFIG_HOME/nemo,
	// else ~/.config/nemo. The guard and the hosts file live there.
	ConfigDir string
	// TerminfoDirs are the directories named by $TERMINFO_DIRS.
	TerminfoDirs []string
	// SystemDirs are searched last (DefaultSystemDirs when built by FromOS).
	SystemDirs []string
	// Path is the search path for ssh and tic ($PATH).
	Path string
	// Mode is the value of NEMO_TERM, else REX_TERM; ModeVar names the
	// variable it came from.
	Mode, ModeVar string
	// Environ is the environment given to ssh and tic (os.Environ()).
	Environ []string
}

// FromOS builds an Env from the process environment.
func FromOS() Env {
	home, _ := os.UserHomeDir()
	e := Env{Home: home, Path: os.Getenv("PATH"), SystemDirs: DefaultSystemDirs, Environ: os.Environ()}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		e.ConfigDir = filepath.Join(x, "nemo")
	} else {
		e.ConfigDir = filepath.Join(home, ".config", "nemo")
	}
	for _, d := range filepath.SplitList(os.Getenv("TERMINFO_DIRS")) {
		if d != "" {
			e.TerminfoDirs = append(e.TerminfoDirs, d)
		}
	}
	if v := os.Getenv("NEMO_TERM"); v != "" {
		e.Mode, e.ModeVar = v, "NEMO_TERM"
	} else if v := os.Getenv("REX_TERM"); v != "" {
		e.Mode, e.ModeVar = v, "REX_TERM"
	}
	return e
}

// TerminfoHome is the account's own terminfo directory, ~/.terminfo.
func (e Env) TerminfoHome() string { return filepath.Join(e.Home, ".terminfo") }

// GuardPath is the ssh guard file nemo writes.
func (e Env) GuardPath() string { return filepath.Join(e.ConfigDir, "ssh_config") }

// HostsPath lists the hosts recorded as having the entry.
func (e Env) HostsPath() string { return filepath.Join(e.ConfigDir, "terminfo-hosts") }

// SSHConfigPath is the account's ssh configuration.
func (e Env) SSHConfigPath() string { return filepath.Join(e.Home, ".ssh", "config") }

// SearchDirs lists the directories searched for the entry, in order
// (TI-FIND-001).
func (e Env) SearchDirs() []string {
	dirs := []string{e.TerminfoHome()}
	dirs = append(dirs, e.TerminfoDirs...)
	return append(dirs, e.SystemDirs...)
}

// entryPaths are the two places a compiled entry can sit inside one
// terminfo directory: under its first letter (Linux, BSD) and under the
// hex code of that letter (macOS and case-insensitive file systems).
func entryPaths(dir, name string) []string {
	return []string{
		filepath.Join(dir, name[:1], name),
		filepath.Join(dir, hexDir(name), name),
	}
}

func hexDir(name string) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[name[0]>>4], digits[name[0]&15]})
}

// FindEntry returns the compiled xterm-rex entry found first, or "".
func (e Env) FindEntry() string {
	for _, d := range e.SearchDirs() {
		for _, p := range entryPaths(d, Name) {
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				return p
			}
		}
	}
	return ""
}

// Decision is the TERM a new pane gets, and why.
type Decision struct {
	Term   string
	Reason string
	// TimedOut is set when ssh did not answer in time and the fallback was
	// chosen for that reason (TI-GUARD-004); the server logs it as a warning.
	TimedOut bool
}

// Decide picks the TERM for new panes (TI-PICK-001): the name given in
// NEMO_TERM or REX_TERM, unless it is empty or "auto"; otherwise the
// automatic rule (Auto).
func Decide(e Env) Decision {
	if d, ok := e.forced(); ok {
		return d
	}
	return Auto(e).Decision
}

func (e Env) forced() (Decision, bool) {
	m := strings.TrimSpace(e.Mode)
	if m == "" || m == "auto" {
		return Decision{}, false
	}
	return Decision{Term: m, Reason: e.ModeVar + " names this terminal type"}, true
}

// AutoResult is the automatic rule's answer with what it examined.
type AutoResult struct {
	Decision
	Entry string // the compiled entry found, or ""
	// Owner tells whether the entry found is nemo's own build or another
	// program's (TI-ENTRY-003); OwnerNone when there is no entry.
	Owner Owner
	SSH   SSHState
}

// Auto applies the automatic rule (TI-PICK-001): xterm-rex once nemo's own
// entry is the one installed and ssh cannot carry the name to a host
// without it, either thanks to the guard, or simply because PATH has no ssh
// program. Another program's xterm-rex describes features nemo's panes
// lack, so it means xterm-256color (TI-PICK-004).
func Auto(e Env) AutoResult {
	r := AutoResult{Entry: e.FindEntry()}
	if r.Entry == "" {
		r.Decision = Decision{Term: Fallback, Reason: "the " + Name + " entry is not installed for this account"}
		return r
	}
	r.Owner = dirOwner(entryDir(r.Entry), Name)
	if r.Owner != OwnerNemo {
		r.Decision = Decision{Term: Fallback, Reason: "the " + Name + " entry installed here is not nemo's (probably the reference Rex's), and it lists features nemo's panes lack"}
		return r
	}
	r.SSH = e.ProbeSSH()
	switch {
	case r.SSH.TimedOut:
		r.Decision = Decision{Term: Fallback, Reason: "ssh did not answer within " + SSHTimeout.String() + ", so it is not known to be guarded", TimedOut: true}
	case r.SSH.Guard == GuardNoClient:
		r.Decision = Decision{Term: Name, Reason: Name + " is installed, and no ssh client could take the name elsewhere"}
	case r.SSH.Guard == GuardActive:
		r.Decision = Decision{Term: Name, Reason: Name + " is installed, and ssh is guarded"}
	default:
		r.Decision = Decision{Term: Fallback, Reason: "ssh would pass " + Name + " on to hosts that may lack the entry"}
	}
	return r
}
