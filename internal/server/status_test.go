// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osc/status"
)

func isBlockEvent(name string) func(event) bool {
	return func(e event) bool { return e.Type == "block_event" && e.Name == name }
}

// statusSession runs script in a new attached session and returns the
// connection and IDs.
func statusSession(t *testing.T, script string) (*evConn, string, string) {
	t.Helper()
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("st", cmdBlock("/bin/sh", "-c", script))
	c.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	return c, cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
}

// covers: STATUS-EVT-001, STATUS-EVT-002, STATUS-METHOD-001
func TestStatusEventsAndExitOrder(t *testing.T) {
	c, _, _ := statusSession(t, `sleep 0.3
printf '\033]7501;state=working:app=demo:msg=SGk=\033\\'
printf '\033]7501;state=done:id=a\007'
sleep 0.2; exit 0`)
	evs := c.until(5*time.Second, isBlockEvent("child_exited"))
	var got []string
	for _, e := range evs {
		if e.Type == "block_event" && strings.HasPrefix(e.Name, "program_status") || e.Name == "child_exited" {
			got = append(got, e.Name)
		}
	}
	want := []string{"program_status_changed", "program_status_changed", "program_status_removed", "child_exited"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// covers: STATUS-WIRE-001
func TestStatusPromptAndReset(t *testing.T) {
	c, _, _ := statusSession(t, `sleep 0.3
printf '\033]7501;state=working\033\\'
printf '\033]133;A\007'
printf '\033]7501;state=working:id=x\033\\'
printf '\033c'
sleep 30`)
	var reasons []string
	for len(reasons) < 2 {
		evs := c.until(5*time.Second, isBlockEvent("program_status_removed"))
		var p struct {
			Payload struct {
				Reason string `json:"reason"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
		reasons = append(reasons, p.Payload.Reason)
	}
	if fmt.Sprint(reasons) != "[prompt reset]" {
		t.Fatalf("removal reasons = %v, want [prompt reset]", reasons)
	}
}

// covers: OSC7501-QUERY-003
func TestStatusQueryReplyTerminator(t *testing.T) {
	for _, tc := range []struct {
		name string
		term string
		t    status.Terminator
	}{{"BEL", `\007`, status.TermBEL}, {"ST", `\033\\`, status.TermST}} {
		t.Run(tc.name, func(t *testing.T) {
			reply := status.QueryReply(tc.t)
			c, sid, bid := statusSession(t, fmt.Sprintf(
				`stty raw -echo; sleep 0.2; printf '\033]7501;?%s'; dd bs=1 count=%d 2>/dev/null | od -An -tx1 -v | tr -d ' \n'; printf '\n<end>'; sleep 30`,
				tc.term, len(reply)))
			deadline := time.Now().Add(5 * time.Second)
			for !strings.Contains(c.capture(sid, bid), "<end>") {
				if time.Now().After(deadline) {
					t.Fatalf("no reply read; screen %q", c.capture(sid, bid))
				}
				time.Sleep(20 * time.Millisecond)
			}
			if got := c.capture(sid, bid); !strings.Contains(got, hex.EncodeToString(reply)) {
				t.Fatalf("screen %q lacks reply %x", got, reply)
			}
		})
	}
}

// covers: TERM-RESIZE-001, TERM-RESIZE-002
func TestResizeBounds(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("rs", cmdBlock("/bin/sh", "-c", "sleep 30"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	call := func(method string, args any) map[string]any {
		var out map[string]any
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": method, "args": args}, &out)
		return out
	}
	for _, bad := range []map[string]any{{"columns": 0, "rows": 5}, {"columns": 70000, "rows": 5}, {"columns": 5}} {
		if e := c.callErr("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize", "args": bad}); e == nil || e.Code != "bad_request" {
			t.Errorf("resize %v = %v, want bad_request", bad, e)
		}
	}
	call("resize", map[string]any{"columns": 65535, "rows": 65535})
	if s := call("size", nil); s["columns"] != float64(65535) || s["rows"] != float64(65535) {
		t.Errorf("size = %v, want 65535x65535", s)
	}
	ts.srv.mu.Lock()
	var b *Block
	for _, sess := range ts.srv.sessions {
		if bb, _ := findBlock(sess, bid); bb != nil {
			b = bb
		}
	}
	ts.srv.mu.Unlock()
	if cols, rows := b.term.vt.Size(); cols > maxGridCols || rows > maxGridRows {
		t.Errorf("grid = %dx%d, want at most %dx%d", cols, rows, maxGridCols, maxGridRows)
	}

	// The data stream's RESIZE frame goes through the same bound.
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Resize(ctx, 65535, 65535); err != nil {
		t.Fatal(err)
	}
	if err := d.Resize(ctx, 80, 30); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if s := call("size", nil); s["columns"] == float64(80) && s["rows"] == float64(30) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("data stream resize not applied")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cols, rows := b.term.vt.Size(); cols != 80 || rows != 30 {
		t.Errorf("grid = %dx%d, want 80x30", cols, rows)
	}
}

// covers: TERM-FORMAT-002
func TestFormatReplyBounded(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	// About 1.5 MB of output, partly control bytes that JSON escapes.
	cr := c.createSession("big", cmdBlock("/bin/sh", "-c", `i=0; while [ $i -lt 20000 ]; do printf 'line %06d \001\002\003 xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n' $i; i=$((i+1)); done; sleep 30`))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	var out struct {
		Content string `json:"content"`
		Total   int    `json:"total"`
		EOF     bool   `json:"eof"`
	}
	waitFor(t, 20*time.Second, "the output", func() bool {
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "format",
			"args": map[string]any{"format": "text"}}, &out)
		return out.Total > 1_000_000
	})
	if len(out.Content) > maxChunk || out.EOF {
		t.Fatalf("reply content %d bytes, eof %v; want at most %d and eof false", len(out.Content), out.EOF, maxChunk)
	}
	// Paging reads it all.
	got := 0
	for off := 0; ; {
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "format",
			"args": map[string]any{"format": "text", "offset": off, "max_bytes": 10 << 20}}, &out)
		got += len(out.Content)
		off += len(out.Content)
		if out.EOF || out.Content == "" {
			break
		}
	}
	if got != out.Total {
		t.Errorf("paged %d bytes of %d", got, out.Total)
	}
}

// covers: TERM-FORMAT-002
func TestChunkAlwaysAdvances(t *testing.T) {
	text := "aé€😀"
	off := 0
	for i := 0; ; i++ {
		if i > len(text) {
			t.Fatal("paging with max_bytes 1 does not finish")
		}
		var r struct {
			Content string `json:"content"`
			EOF     bool   `json:"eof"`
		}
		b, _ := json.Marshal(chunk(text, off, 1))
		_ = json.Unmarshal(b, &r)
		c := r.Content
		if c == "" && !r.EOF {
			t.Fatalf("empty chunk at offset %d", off)
		}
		off += len(c)
		if r.EOF {
			break
		}
	}
	if off != len(text) {
		t.Errorf("read %d bytes of %d", off, len(text))
	}
}

// covers: TERM-TITLE-001
func TestTitleChanged(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	// Spaced out beyond the coalescing gap (TERM-RATE-001).
	script := `for s in '0;A' '0;A' '1;icon' '2;B' '2;' '0;C'; do printf '\033]%s\007' "$s"; sleep 0.1; done; ` +
		`printf '\033c\033]0;done\007'; exec sleep 600`
	c.call("session.attach_all", map[string]any{"event_scope": "all"}, nil) // from the very first byte
	c.createSession("title", cmdBlock("/bin/sh", "-c", script))
	var titles []string
	c.until(5*time.Second, func(e event) bool {
		if e.Type != "block_event" || e.Name != "title_changed" {
			return false
		}
		var p struct {
			Payload struct {
				Title string `json:"title"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		titles = append(titles, p.Payload.Title)
		return p.Payload.Title == "done"
	})
	if got := strings.Join(titles, "|"); got != "A|A|B||C|done" {
		t.Errorf("titles = %q, want A|A|B||C|done (OSC 1 is not a title)", got)
	}
}

// covers: TERM-RATE-001
func TestTitleFloodCoalesced(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	c.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)
	script := `i=0; while [ $i -lt 3000 ]; do printf '\033]0;t%d\007' $i; i=$((i+1)); done; printf '\033]0;last\007'; exec sleep 600`
	c.createSession("flood", cmdBlock("/bin/sh", "-c", script))
	n := 0
	c.until(10*time.Second, func(e event) bool {
		if e.Name != "title_changed" {
			return false
		}
		n++
		return strings.Contains(string(e.Payload), `"title":"last"`)
	})
	if n > 300 {
		t.Errorf("%d title events for 3001 titles; want them coalesced", n)
	}
}

// covers: STATUS-EVT-001
func TestStatusOwnerKeptAfterLaterExit(t *testing.T) {
	statusOf := func(c *evConn, sid, bid string) string {
		var out json.RawMessage
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "program_status"}, &out)
		return string(out)
	}
	open := func(script string) (*evConn, string, string) {
		ts := startServer(t, nil)
		c := dial(t, ts)
		cr := c.createSession("st", &layout{Block: &blockSpec{Options: map[string]any{
			"command": []string{"/bin/sh", "-c", script}, "exit": map[string]any{"on_completion": false}}}})
		c.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
		return c, cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	}
	// Reports, lives on for a while, then exits: the owner stays.
	c, sid, bid := open(`printf '\033]7501;state=done:id=late\033\\'; sleep 0.5; exit 0`)
	c.until(5*time.Second, func(e event) bool { return e.Name == "child_exited" })
	if s := statusOf(c, sid, bid); !strings.Contains(s, `"owner"`) {
		t.Errorf("owner lost after a later exit: %s", s)
	}
	// Reports and exits at once: no owner.
	c2, sid2, bid2 := open(`printf '\033]7501;state=done:id=quick\033\\'; exit 0`)
	c2.until(5*time.Second, func(e event) bool { return e.Name == "child_exited" })
	time.Sleep(2 * ownerConfirm)
	if s := statusOf(c2, sid2, bid2); strings.Contains(s, `"owner"`) {
		t.Errorf("owner kept for a program that exited at once: %s", s)
	}
}
