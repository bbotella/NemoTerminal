// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"testing"
	"time"
)

// covers: CLI-FOCUS-001
func TestRequestFields(t *testing.T) {
	block := map[string]any{"flavor": "f"}
	has := func(m map[string]any, k string) bool { _, ok := m[k]; return ok }

	if r := newSplitRequest("s", "b", "horizontal", "after", 0.5, block, true); r["focus"] != true {
		t.Errorf("split with focus: %v", r)
	}
	if r := newSplitRequest("s", "b", "horizontal", "after", 0.5, block, false); has(r, "focus") {
		t.Errorf("split --focus=false sends focus: %v", r)
	}
	if r := newWindowRequest("s", "", block, true, false); has(r, "focus") || has(r, "window_label") {
		t.Errorf("window new by default: %v", r)
	}
	if r := newWindowRequest("s", "w", block, false, false); r["focus"] != false || r["window_label"] != "w" {
		t.Errorf("window new --focus=false: %v", r)
	}
	for _, f := range []bool{true, false} {
		if r := newWindowRequest("s", "", block, f, true); r["focus"] != f {
			t.Errorf("run with focus %v: %v", f, r)
		}
	}
	tg := &target{SessionID: "s", BlockID: "b"}
	if r := blockCallRequest(tg, "size", nil); has(r, "args") {
		t.Errorf("block call without ARGS: %v", r)
	}
	if r := blockCallRequest(tg, "size", map[string]any{}); !has(r, "args") {
		t.Errorf("block call with ARGS: %v", r)
	}

	// The payloads on the wire.
	clearNemoEnv(t)
	t.Setenv("HOME", tmpShort(t))
	fs := startFakeServer(t)
	for _, c := range []struct {
		args    []string
		payload string
	}{
		{[]string{"block", "types"}, ""},
		{[]string{"config", "reload"}, "{}"},
	} {
		g := &globals{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
		root := newRoot(g)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"-S", fs.ep, "--autostart=false", "--timeout", "5s"}, c.args...))
		_ = root.Execute()
		fs.mu.Lock()
		fc := fs.conns[len(fs.conns)-1]
		fs.mu.Unlock()
		select {
		case <-fc.done:
		case <-time.After(5 * time.Second):
		}
		if len(fc.payloads) == 0 || string(fc.payloads[0]) != c.payload {
			t.Errorf("%v: payloads %q, want first %q", c.args, fc.payloads, c.payload)
		}
	}
}
