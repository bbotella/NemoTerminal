// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"os"
	"path/filepath"
)

// FS is the file access Lookup needs.
type FS interface {
	// Executable reports whether path is a regular file that may be
	// executed.
	Executable(path string) bool
	// SameFile reports whether a and b lead to the same file once symbolic
	// links are followed.
	SameFile(a, b string) bool
}

// Lookup finds the file a restart executes for program, the first element
// of a trusted command (RESUME-RULE-032). running lists the files the
// process was (its executable and, for a launcher, the script); cwd is the
// program's directory; path holds the PATH entries the program was started
// with. It returns the absolute file, or "" and one of program_not_found,
// program_in_dir or program_differs. (nemo addition.)
func Lookup(program string, path []string, cwd string, running []string, fsys FS) (string, string) {
	isRunning := func(f string) bool {
		for _, r := range running {
			if r != "" && fsys.SameFile(f, r) {
				return true
			}
		}
		return false
	}
	if filepath.IsAbs(program) {
		if !fsys.Executable(program) {
			return "", ReasonProgramNotFound
		}
		if len(running) > 0 && !isRunning(program) {
			return "", ReasonProgramDiffers
		}
		return program, ""
	}
	if !isBare(program) {
		return "", ReasonProgramNotFound
	}
	var found []string
	for _, dir := range path {
		if dir == "" || !filepath.IsAbs(dir) {
			continue // a relative entry would depend on the directory
		}
		f := filepath.Join(dir, program)
		if fsys.Executable(f) {
			found = append(found, f)
		}
	}
	if len(found) == 0 {
		return "", ReasonProgramNotFound
	}
	inDir := func(f string) bool {
		return cwd != "" && filepath.IsAbs(cwd) && within(f, filepath.Clean(cwd))
	}
	if len(running) == 0 {
		for _, f := range found {
			if !inDir(f) {
				return f, ""
			}
		}
		return "", ReasonProgramInDir
	}
	allInDir := true
	for _, f := range found {
		if isRunning(f) {
			return f, ""
		}
		if !inDir(f) {
			allInDir = false
		}
	}
	if allInDir {
		return "", ReasonProgramInDir
	}
	return "", ReasonProgramDiffers
}

// OSFS is the FS of the running system.
type OSFS struct{}

// Executable implements FS.
func (OSFS) Executable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
}

// SameFile implements FS.
func (OSFS) SameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(sa, sb)
}

// RestartFile pins a live decision to its launch-time executable. A
// replacement command names a different program on purpose. An interpreter
// whose title overwrote argv no longer identifies its script, so neither
// case can vouch for a file inside the working directory.
func (r *Rules) RestartFile(in Input, d Decision, path []string) (string, string) {
	if !d.Trusted || len(d.Command) == 0 {
		return "", ReasonProgramNotFound
	}
	views, _ := in.views()
	var files []string
	for _, v := range views {
		files = append(files, v.files...)
	}
	for i := range r.list {
		rule := &r.list[i]
		if rule.Name == d.Rule && rule.Detect && len(rule.Run) > 0 {
			files = nil
			break
		}
	}
	if len(views) == 1 && launchers[filepath.Base(in.ProgramPath)] && len(in.Launch) > 0 &&
		!launchers[filepath.Base(in.Launch[0])] && !filepath.IsAbs(d.Command[0]) {
		files = nil
	}
	f, reason := Lookup(d.Command[0], path, in.Cwd, files, OSFS{})
	if f != "" && len(files) == 0 && !filepath.IsAbs(d.Command[0]) && filepath.IsAbs(in.Cwd) &&
		within(in.resolve(f), in.resolve(in.Cwd)) {
		return "", ReasonProgramInDir
	}
	return f, reason
}
