// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// layoutCLI runs nemo with args against the server of g and returns the
// exit code and the error text.
func layoutCLI(t *testing.T, g *globals, args ...string) (int, string) {
	t.Helper()
	g2 := &globals{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	root := newRoot(g2)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"-S", g.server, "--autostart=false", "--timeout", "5s"}, args...))
	err := root.Execute()
	if err == nil {
		return 0, ""
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code, err.Error()
	}
	if isUsage(err) {
		return exitUsage, err.Error()
	}
	return 1, err.Error()
}

type lcView struct {
	Active  string `json:"active_window_id"`
	Windows []struct {
		WindowID string `json:"window_id"`
		Label    string `json:"label"`
		Focused  string `json:"focused_block_id"`
		Zoomed   string `json:"zoomed_block_id"`
		Layers   []struct {
			Layout layoutNode `json:"layout"`
		} `json:"layers"`
	} `json:"windows"`
}

type layoutNode struct {
	BlockID string `json:"block_id"`
	Split   *struct {
		Direction string     `json:"direction"`
		Ratio     float64    `json:"ratio"`
		Before    layoutNode `json:"before"`
		After     layoutNode `json:"after"`
	} `json:"split"`
}

func lcViewOf(t *testing.T, c *clientcore.Conn, sid string) lcView {
	t.Helper()
	var v lcView
	ghCall(t, c, "session.view", map[string]any{"session_id": sid}, &v)
	return v
}

// layoutSession makes session "g" with window W = a | b, labelled blocks.
func layoutSession(t *testing.T, g *globals, c *clientcore.Conn) (sid string, a, b string) {
	t.Helper()
	sid, a = ghSession(t, c)
	ghCall(t, c, "session.set_block_label", map[string]any{"session_id": sid, "block_id": a, "label": "a"}, nil)
	var sp struct {
		BlockIDs []string `json:"block_ids"`
	}
	ghCall(t, c, "session.new_split", map[string]any{"session_id": sid, "anchor_id": a, "direction": "horizontal",
		"side": "after", "layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "label": "b", "options": map[string]any{"command": []string{"/bin/sleep", "60"}}}}}, &sp)
	return sid, a, sp.BlockIDs[0]
}

// covers: LAYOUT-CLI-MOVE-001, LAYOUT-CLI-SWAP-001, LAYOUT-CLI-RESIZE-001
func TestMoveSwapCommands(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, a, b := layoutSession(t, g, c)
	// b moves left of a, with 30% of the space: ratio 0.3 on the before side.
	if code, msg := layoutCLI(t, g, "move", "-s", "g", "b", "left", "a", "--ratio", "30"); code != 0 {
		t.Fatalf("move: %d %s", code, msg)
	}
	l := lcViewOf(t, c, sid).Windows[0].Layers[0].Layout
	if l.Split == nil || l.Split.Before.BlockID != b || l.Split.After.BlockID != a || l.Split.Ratio != 0.3 {
		t.Fatalf("after move left: %+v", l)
	}
	// Right with 33%: the moved block is after, so the ratio is 1-0.33.
	if code, msg := layoutCLI(t, g, "move", "-s", "g", "b", "right", "a", "--ratio", "33"); code != 0 {
		t.Fatalf("move right: %d %s", code, msg)
	}
	l = lcViewOf(t, c, sid).Windows[0].Layers[0].Layout
	pct := 0.33
	if l.Split.After.BlockID != b || l.Split.Ratio != 1-pct {
		t.Fatalf("after move right: %+v", l)
	}
	if code, msg := layoutCLI(t, g, "swap", "-s", "g", "a", "b"); code != 0 {
		t.Fatalf("swap: %d %s", code, msg)
	}
	l = lcViewOf(t, c, sid).Windows[0].Layers[0].Layout
	if l.Split.Before.BlockID != b || l.Split.After.BlockID != a {
		t.Fatalf("after swap: %+v", l)
	}
	for _, c := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"move", "a"}, 2, "requires DIRECTION and ANCHOR, with an optional BLOCK"},
		{[]string{"move", "a", "sideways", "b"}, 2, `invalid split direction "sideways" (want right, left, above, or below)`},
		{[]string{"move", "a", "left", "b", "--ratio", "100"}, 2, "--ratio takes a percentage from 1 to 99"},
		{[]string{"move", "-s", "g", "a", "left", "a"}, 2, "block and anchor are the same block"},
		{[]string{"swap", "-s", "g", "a", "a"}, 1, "block_id and other_block_id must differ"},
		{[]string{"resize"}, 1, "is not implemented"},
	} {
		code, msg := layoutCLI(t, g, c.args...)
		if code != c.code || !strings.Contains(msg, c.msg) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, msg, c.code, c.msg)
		}
	}
}

// covers: LAYOUT-CLI-FOCUS-001, LAYOUT-CLI-BLOCK-001, LAYOUT-CLI-WINFOCUS-001
func TestFocusCommands(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, a, b := layoutSession(t, g, c)
	focused := func() string { v := lcViewOf(t, c, sid); return v.Windows[0].Focused }
	for _, step := range []struct {
		args []string
		want string
	}{
		{[]string{"focus", "-s", "g", "left"}, a},
		{[]string{"focus", "-s", "g", "left"}, a},
		{[]string{"focus", "-s", "g", "left", "--wrap"}, b},
		{[]string{"focus", "-s", "g", "next", "--wrap"}, a},
		{[]string{"focus", "-s", "g", "b"}, b},
		{[]string{"block", "focus", "-s", "g", "a"}, a},
		{[]string{"focus", "-s", "g", "-w", "1", "b"}, b},
	} {
		if code, msg := layoutCLI(t, g, step.args...); code != 0 {
			t.Fatalf("%v: %d %s", step.args, code, msg)
		}
		if got := focused(); got != step.want {
			t.Errorf("%v: focused %s, want %s", step.args, got, step.want)
		}
	}
	if code, msg := layoutCLI(t, g, "zoom", "-s", "g", "a", "--on"); code != 0 {
		t.Fatalf("zoom: %d %s", code, msg)
	}
	if v := lcViewOf(t, c, sid).Windows[0]; v.Zoomed != a || v.Focused != a {
		t.Errorf("after zoom: %+v", v)
	}
	ghCall(t, c, "session.new_window", map[string]any{"session_id": sid, "window_label": "two", "layout": sleeper}, nil)
	if code, msg := layoutCLI(t, g, "window", "focus", "-s", "g", "next", "--wrap"); code != 0 {
		t.Fatalf("window focus: %d %s", code, msg)
	}
	if v := lcViewOf(t, c, sid); v.Active != v.Windows[0].WindowID {
		t.Errorf("window focus next --wrap did not go round")
	}
	if code, msg := layoutCLI(t, g, "focus", "-s", "g", "2"); code != 0 {
		t.Fatalf("focus 2: %d %s", code, msg)
	}
	if v := lcViewOf(t, c, sid); v.Active != v.Windows[1].WindowID {
		t.Errorf("focus 2 did not select the second window")
	}
	for _, c := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"focus"}, 2, "direction or target is required"},
		{[]string{"focus", "a", "b"}, 2, "accepts 1 arg, received 2"},
		{[]string{"focus", "-w", "1", "left"}, 2, "--window cannot be used with directions, next, or prev"},
		{[]string{"focus", "--wrap", "a"}, 2, "--wrap can only be used with directions, next, or prev"},
		{[]string{"focus", "-s", "g", "nosuch"}, 3, `block or window target "nosuch" not found`},
		{[]string{"window", "focus", "--wrap", "two"}, 2, "--wrap can only be used with next or prev"},
		{[]string{"zoom", "a", "-b", "a"}, 2, "BLOCK and --block cannot be used together"},
	} {
		code, msg := layoutCLI(t, g, c.args...)
		if code != c.code || !strings.Contains(msg, c.msg) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, msg, c.code, c.msg)
		}
	}
}

// covers: LAYOUT-CLI-WINMOVE-001, LAYOUT-CLI-SESSMOVE-001
func TestPlaceBefore(t *testing.T) {
	order := []string{"A", "B", "C", "D"}
	for _, c := range []struct {
		moved, after string
		index        int
		want         string
	}{
		{"D", "", 1, "A"}, {"A", "", 1, "B"}, {"A", "", 3, "D"}, {"A", "", 4, ""}, {"B", "", 9, ""},
		{"A", "B", 0, "C"}, {"C", "B", 0, "D"}, {"A", "D", 0, ""}, {"B", "A", 0, "C"},
	} {
		if got := placeBefore(order, c.moved, c.after, c.index); got != c.want {
			t.Errorf("placeBefore(%s after=%q index=%d) = %q, want %q", c.moved, c.after, c.index, got, c.want)
		}
	}
}

// covers: LAYOUT-CLI-WINMOVE-001, LAYOUT-CLI-SESSMOVE-001
func TestWindowAndSessionMoveCommands(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, _, _ := layoutSession(t, g, c)
	for _, l := range []string{"two", "three"} {
		ghCall(t, c, "session.new_window", map[string]any{"session_id": sid, "window_label": l, "layout": sleeper}, nil)
	}
	labels := func(id string) string {
		var ls []string
		for _, w := range lcViewOf(t, c, id).Windows {
			ls = append(ls, w.Label)
		}
		return strings.Join(ls, ",")
	}
	first := lcViewOf(t, c, sid).Windows[0].Label
	for _, step := range []struct {
		args []string
		want string
	}{
		{[]string{"window", "move", "-s", "g", "three", "--index", "1"}, "three," + first + ",two"},
		{[]string{"window", "move", "-s", "g", "three", "--after", "two"}, first + ",two,three"},
		{[]string{"window", "move", "-s", "g", "two", "--before", "1"}, "two," + first + ",three"},
	} {
		if code, msg := layoutCLI(t, g, step.args...); code != 0 {
			t.Fatalf("%v: %d %s", step.args, code, msg)
		}
		if got := labels(sid); got != step.want {
			t.Errorf("%v: order %s, want %s", step.args, got, step.want)
		}
	}
	var cr struct {
		SessionID string `json:"session_id"`
	}
	ghCall(t, c, "session.create", map[string]any{"label": "other", "initial_windows": []any{map[string]any{"layout": sleeper}}}, &cr)
	ghCall(t, c, "session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	if code, msg := layoutCLI(t, g, "session", "move", "other", "--index", "1"); code != 0 {
		t.Fatalf("session move: %d %s", code, msg)
	}
	var list struct {
		Sessions []struct {
			Label string `json:"label"`
		} `json:"sessions"`
	}
	ghCall(t, c, "session.list", nil, &list)
	if len(list.Sessions) != 2 || list.Sessions[0].Label != "other" {
		t.Errorf("sessions after move = %+v", list.Sessions)
	}
	if code, msg := layoutCLI(t, g, "window", "move", "-s", "g", "three", "--to", "other", "--index", "1", "--focus"); code != 0 {
		t.Fatalf("window move --to: %d %s", code, msg)
	}
	if got := labels(cr.SessionID); !strings.HasPrefix(got, "three,") {
		t.Errorf("destination windows = %s", got)
	}
	if v := lcViewOf(t, c, cr.SessionID); v.Active != v.Windows[0].WindowID {
		t.Errorf("--focus did not make the window active")
	}
	for _, c := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"window", "move", "-s", "g", "two"}, 2, "at least one of the flags"},
		{[]string{"window", "move", "-s", "g", "two", "--index", "0"}, 2, "--index must be a positive integer"},
		{[]string{"window", "move", "-s", "g", "two", "--index", "1", "--focus"}, 2, "--focus needs --to"},
		{[]string{"window", "move", "-s", "g", "two", "--to", "g"}, 1, "the window is already in that session"},
		{[]string{"session", "move", "g", "--before", "g"}, 1, "before_session_id must identify a different session"},
	} {
		code, msg := layoutCLI(t, g, c.args...)
		if code != c.code || !strings.Contains(msg, c.msg) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, msg, c.code, c.msg)
		}
	}
}
