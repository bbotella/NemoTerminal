// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import "github.com/bbotella/NemoTerminal/internal/tui/input"

// The sidebar's keys (TUI-LAYOUT-005): ui.focus_sidebar moves the keys
// into it; arrows choose a row, Enter shows it, Escape gives the keys
// back.

// sideRow is the selected row: the one moved to, else the window shown.
func (u *UI) sideRow() int {
	if u.sideSel >= 0 && u.sideSel < len(u.sideTargets) {
		return u.sideSel
	}
	if v := u.st.View; v != nil {
		for i, t := range u.sideTargets {
			if t.session == v.SessionID && t.window == v.ActiveWindowID {
				return i
			}
		}
	}
	return 0
}

func (u *UI) leaveSidebar() {
	if !u.sideFocus {
		return
	}
	u.sideFocus, u.sideSel = false, -1
	if u.finder == nil && u.prompt == nil {
		u.router.SetMatching(true)
	}
}

func (u *UI) sidebarInput(e input.Event) {
	if e.Kind != input.Key && e.Kind != input.Perform {
		return
	}
	k := e.Key
	if k.Action == "release" {
		return
	}
	n := len(u.sideTargets)
	switch {
	case k.Key == "escape" || (k.Key == "key_c" && k.Mods == "ctrl"):
		u.leaveSidebar()
	case k.Key == "enter":
		row := u.sideRow()
		u.leaveSidebar()
		u.sidebarClick(row)
	case n == 0:
	case k.Key == "arrow_up" || (k.Key == "key_k" && k.Mods == "") || (k.Key == "key_p" && k.Mods == "ctrl"):
		u.sideSel = max(u.sideRow()-1, 0)
	case k.Key == "arrow_down" || (k.Key == "key_j" && k.Mods == "") || (k.Key == "key_n" && k.Mods == "ctrl"):
		u.sideSel = min(u.sideRow()+1, n-1)
	case k.Key == "home":
		u.sideSel = 0
	case k.Key == "end":
		u.sideSel = n - 1
	}
}
