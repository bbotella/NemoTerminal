// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "strings"

// outerTerminalVar reports whether an environment variable describes the
// terminal the server was started from rather than the pane's own terminal:
// such variables are left out of a pane's environment (TERM-ENV-002). The
// families are those the reference removes (observed), except that
// TERMINFO_DIRS is kept: it is the account's own search path, and the
// pane's TERM is chosen with it (TI-FIND-001).
func outerTerminalVar(k string) bool {
	switch k {
	case "TERM", "COLORTERM", "COLORFGBG", "STY", "WINDOW", "WINDOWID", "SCREENDIR", "CONEMUANSI", "TERMINFO":
		return true
	}
	for _, p := range []string{
		"TERM_", "TERMINAL_", "LC_TERMINAL",
		"GHOSTTY_", "KITTY_", "WEZTERM_", "ITERM", "KONSOLE_", "ALACRITTY_", "WT_", "VTE_",
		"VSCODE_", "WARP_", "HYPER_", "TABBY_", "CONEMU", "TMUX", "ZELLIJ", "STY_",
	} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// engine is the terminal engine for a new pane: terminal.engine from the
// configuration last read successfully, or the build's default
// (CFG-SET-005). A pane keeps its engine for its life.
func (s *Server) engine() string {
	name := ""
	if good, _, _ := s.configState().snapshot(); good != nil {
		for _, st := range good.Settings {
			if st.Key == "terminal.engine" {
				name, _ = st.Value.(string)
			}
		}
	}
	return name
}

// termProgram returns the TERM_PROGRAM and TERM_PROGRAM_VERSION a new pane
// gets (TERM-ENV-003): "nemo" and the server's version unless the
// configuration's terminal.program says otherwise. An empty name means
// neither variable is set; an empty version leaves TERM_PROGRAM_VERSION out.
func (s *Server) termProgram() (name, version string) {
	name, version = "nemo", s.cfg.Version
	versionSet := false
	if good, _, _ := s.configState().snapshot(); good != nil {
		for _, st := range good.Settings {
			switch st.Key {
			case "terminal.program":
				name, _ = st.Value.(string) // false: none
				if !versionSet {
					version = ""
				}
			case "terminal.program_version":
				version, _ = st.Value.(string)
				versionSet = true
			}
		}
	}
	if name == "nemo" && !versionSet {
		version = s.cfg.Version
	}
	if name == "" {
		return "", ""
	}
	return name, version
}
