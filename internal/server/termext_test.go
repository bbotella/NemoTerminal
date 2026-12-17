// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// bm calls a terminal block method.
func (c *evConn) bm(sid, bid, method string, args any, out any) {
	c.t.Helper()
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": method, "args": args}, out)
}

func (c *evConn) bmErr(sid, bid, method string, args any) (string, string) {
	c.t.Helper()
	pe := c.callErr("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": method, "args": args})
	return pe.Code, pe.Message
}

func oneBlock(t *testing.T, c *evConn, label string, argv ...string) (string, string) {
	t.Helper()
	cr := c.createSession(label, cmdBlock(argv...))
	return cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
}

// covers: TERM-FORMAT-002
func TestCutJSON(t *testing.T) {
	for _, tc := range []struct {
		s        string
		max, end int
	}{
		{"hi  \n\n mid", 5, 4}, // "\n" takes 2 (observed)
		{"\n", 1, 1},           // never empty
		{"é漢\"\\  ", 3, 2},     // é is 2 bytes; 漢 would need 3 more
		{"é漢\"\\  ", 5, 5},     // é漢
		{"é漢\"\\  ", 7, 6},     // é漢"
		{"<div", 6, 1},         // < takes 6, as an HTML-escaping encoder writes it
		{"a\x01b", 7, 2},       // a control character takes 6
		{"\xa2\xa2\"", 2, 2},   // stray bytes take 1 each
		{strings.Repeat("x", 10), 100, 10},
	} {
		if got := cutJSON(tc.s, 0, tc.max); got != tc.end {
			t.Errorf("cutJSON(%q, %d) = %d, want %d", tc.s, tc.max, got, tc.end)
		}
	}
}

// covers: TERM-FORMAT-001, TERM-FORMAT-002, TERM-BLOB-001
func TestFormatAndBlobRead(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, bid := oneBlock(t, c, "fmt", "/bin/sh", "-c", `printf 'hi  \n\n mid\n\n\n'; exec sleep 60`)
	var full struct {
		Content string `json:"content"`
	}
	waitFor(t, 5*time.Second, "the output", func() bool {
		c.bm(sid, bid, "format", map[string]any{}, &full)
		return strings.Contains(full.Content, "mid")
	})
	if full.Content != "hi  \n\n mid" {
		t.Fatalf("format = %q", full.Content)
	}
	var raw map[string]json.RawMessage
	c.bm(sid, bid, "format", map[string]any{"max_bytes": 1000}, &raw)
	if string(raw["total"]) != "10" || string(raw["eof"]) != "true" || raw["id"] != nil {
		t.Fatalf("fitting reply = %v", raw)
	}
	raw = nil
	c.bm(sid, bid, "format", map[string]any{"max_bytes": 5}, &raw)
	if string(raw["content"]) != `"hi  "` || string(raw["id"]) != "1" || string(raw["total"]) != "10" || raw["eof"] != nil {
		t.Fatalf("cut reply = %v", raw)
	}
	var r struct {
		ID    int    `json:"id"`
		Data  string `json:"data"`
		Total int    `json:"total"`
		EOF   bool   `json:"eof"`
	}
	c.bm(sid, bid, "blob_read", map[string]any{"id": 1, "offset": 4, "max_bytes": 3}, &r)
	if r.ID != 1 || r.Data != "\n" || r.Total != 10 || r.EOF {
		t.Fatalf("blob_read = %+v", r)
	}
	c.bm(sid, bid, "blob_read", map[string]any{"offset": 4}, &r) // the newest, 48 KiB
	if r.Data != "\n\n mid" || !r.EOF {
		t.Fatalf("blob_read newest = %+v", r)
	}
	c.bm(sid, bid, "blob_read", map[string]any{"id": 1, "offset": 99}, &r)
	if r.Data != "" || !r.EOF {
		t.Fatalf("blob_read past the end = %+v", r)
	}
	for _, tc := range []struct {
		method string
		args   map[string]any
		code   string
		msg    string
	}{
		{"format", map[string]any{"format": "bogus"}, "bad_request", `unknown format "bogus", want "text", "html", or "vt"`},
		{"format", map[string]any{"max_bytes": -1}, "bad_request", "max_bytes -1 is negative"},
		{"blob_read", map[string]any{"offset": -1}, "bad_request", "offset -1 is negative"},
		{"blob_read", map[string]any{"id": 9}, "not_found", "result 9"},
		{"clipboard_read", map[string]any{}, "not_found", "no clipboard write is stored"},
	} {
		code, msg := c.bmErr(sid, bid, tc.method, tc.args)
		if code != tc.code || !strings.Contains(msg, tc.msg) {
			t.Errorf("%s %v: %s %q, want %s %q", tc.method, tc.args, code, msg, tc.code, tc.msg)
		}
	}
}

// covers: TERM-BLOB-002
func TestResultStore(t *testing.T) {
	var s resultStore
	now := time.Now()
	for i := 0; i < 6; i++ {
		s.add("r", now)
	}
	for id := 1; id <= 6; id++ {
		_, ok := s.get(id, now, resultLifetime)
		if want := id > 2; ok != want {
			t.Errorf("result %d kept = %v, want %v", id, ok, want)
		}
	}
	if r, ok := s.get(0, now, resultLifetime); !ok || r.id != 6 {
		t.Errorf("newest = %+v", r)
	}
	if _, ok := s.get(6, now.Add(resultLifetime), resultLifetime); ok {
		t.Error("an expired result was read")
	}
}

// The store also drops its oldest results while they take more than
// keptBytes, the newest always kept.
//
// covers: TERM-BLOB-002
func TestResultStoreBytes(t *testing.T) {
	var s resultStore
	now := time.Now()
	big := strings.Repeat("x", 30<<20) // shared: the store only counts it
	for i := 0; i < 3; i++ {
		s.add(big, now)
	}
	if len(s.items) != 2 || s.items[0].id != 2 || s.bytes != 2*len(big) {
		t.Fatalf("kept %d results from id %d, %d bytes", len(s.items), s.items[0].id, s.bytes)
	}
	huge := big + big + big
	s.add(huge, now)
	if len(s.items) != 1 || s.items[0].id != 4 || s.bytes != len(huge) {
		t.Fatalf("kept %d results, %d bytes; want only the newest", len(s.items), s.bytes)
	}
	s.add("r", now)
	if len(s.items) != 1 || s.items[0].id != 5 {
		t.Fatalf("kept %d results", len(s.items))
	}
	if _, ok := s.get(0, now.Add(resultLifetime), resultLifetime); ok || s.bytes != 0 {
		t.Fatalf("expired results still count %d bytes", s.bytes)
	}
}

// covers: TERM-FORMAT-002, TERM-FORMAT-008
func TestFormatLargeOutput(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	// About 1.3 MB of output: too much for one reply without max_bytes.
	sid, bid := oneBlock(t, c, "big", "/bin/sh", "-c", `i=0; while [ $i -lt 16000 ]; do printf '%05d%075d\n' $i 0; i=$((i+1)); done; exec sleep 60`)
	var first struct {
		Content string `json:"content"`
		ID      int    `json:"id"`
		Total   int    `json:"total"`
	}
	waitFor(t, 30*time.Second, "the output", func() bool {
		c.bm(sid, bid, "format", map[string]any{"max_bytes": maxReadBytes}, &first)
		return first.Total == 16000*81-1
	})
	if first.ID == 0 || len(first.Content) >= first.Total {
		t.Fatalf("first page: id %d, %d of %d bytes", first.ID, len(first.Content), first.Total)
	}
	got := first.Content
	for {
		var r struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		c.bm(sid, bid, "blob_read", map[string]any{"id": first.ID, "offset": len(got), "max_bytes": maxReadBytes}, &r)
		got += r.Data
		if r.EOF {
			break
		}
	}
	if len(got) != first.Total || !strings.HasSuffix(got, "15999"+strings.Repeat("0", 75)) {
		t.Fatalf("paged %d bytes of %d", len(got), first.Total)
	}
	if code, msg := c.bmErr(sid, bid, "format", map[string]any{}); code != "too_large" || msg != "control response exceeds 1048576 bytes" {
		t.Fatalf("unbounded format: %s %q", code, msg)
	}
	// Past the render limit, a paged format fails too.
	defer func(n int) { formatLimit = n }(formatLimit)
	formatLimit = 1 << 20
	for _, f := range []string{"text", "html", "vt"} {
		if code, msg := c.bmErr(sid, bid, "format", map[string]any{"format": f, "max_bytes": 1000}); code != "too_large" || msg != "format output exceeds 1048576 bytes" {
			t.Fatalf("%s format past the limit: %s %q", f, code, msg)
		}
	}
}

// covers: TERM-PWD-001, TERM-TITLE-002
func TestPwdAndTitle(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	c.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)
	script := `printf '\033]7;file://h/a\007\033]0;T1\007'; sleep 0.2; printf '\033]7;\007'; sleep 0.2; ` +
		`printf '\033]1337;CurrentDir=/x/y\007'; sleep 0.2; read x; printf '\033c'; exec sleep 60`
	sid, bid := oneBlock(t, c, "pwd", "/bin/sh", "-c", script)
	var pwds []string
	c.until(5*time.Second, func(e event) bool {
		if e.Type != "block_event" || e.Name != "pwd_changed" {
			return false
		}
		var p struct {
			Payload struct {
				Pwd   string `json:"pwd"`
				Owner *struct {
					PID int `json:"pid"`
				} `json:"owner"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		if p.Payload.Owner == nil {
			t.Errorf("pwd_changed without an owner: %s", e.Raw)
		}
		pwds = append(pwds, p.Payload.Pwd)
		return len(pwds) == 3
	})
	if got := strings.Join(pwds, "|"); got != "file://h/a||/x/y" {
		t.Fatalf("pwd_changed = %q", got)
	}
	var raw map[string]json.RawMessage
	c.bm(sid, bid, "pwd", nil, &raw)
	if string(raw["pwd"]) != `"/x/y"` || raw["owner"] == nil {
		t.Fatalf("pwd = %v", raw)
	}
	raw = nil
	c.bm(sid, bid, "title", nil, &raw)
	if string(raw["title"]) != `"T1"` {
		t.Fatalf("title = %v", raw)
	}
	c.bm(sid, bid, "write", map[string]any{"data": "\n"}, nil)
	waitFor(t, 5*time.Second, "the reset", func() bool {
		raw = nil
		c.bm(sid, bid, "pwd", nil, &raw)
		return len(raw) == 0
	})
	raw = nil
	c.bm(sid, bid, "title", nil, &raw)
	if string(raw["title"]) != `""` || raw["owner"] != nil {
		t.Fatalf("title after RIS = %v", raw)
	}
}

// covers: TERM-CLIP-001, TERM-CLIP-002
func TestClipboard(t *testing.T) {
	for _, tc := range []struct {
		body string
		text string
		ok   bool
	}{
		{"c;aGVsbG8=", "hello", true},
		{"p;Yg==", "b", true},
		{";ZA==", "d", true},
		{"c;ZA", "d", true},
		{"s0;Yw==", "", false},
		{"c;?", "", false},
		{"c;!!!", "", false},
		{"c;", "", false},
		{"x;YQ==", "", false},
		{"cYQ==", "", false},
	} {
		text, ok := parseClipboard([]byte(tc.body))
		if ok != tc.ok || text != tc.text {
			t.Errorf("parseClipboard(%q) = %q, %v", tc.body, text, ok)
		}
	}
	ts := startServer(t, nil)
	c := dial(t, ts)
	c.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)
	big := strings.Repeat("y", 49151)
	script := `printf '\033]52;c;YQ==\007'; printf '\033]52;c;%s\007' "$(printf '%s' "$BIG" | base64 | tr -d '\n')"; exec sleep 60`
	cr := c.createSession("clip", &layout{Block: &blockSpec{Options: map[string]any{"command": []string{"/bin/sh", "-c", script}, "env": map[string]string{"BIG": big}}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	var got []string
	c.until(5*time.Second, func(e event) bool {
		if e.Type != "block_event" || e.Name != "clipboard_written" {
			return false
		}
		var p struct {
			Payload map[string]json.RawMessage `json:"payload"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		got = append(got, string(p.Payload["id"])+":"+string(p.Payload["bytes"])+":"+string(p.Payload["text"]))
		return len(got) == 2
	})
	if want := `1:1:"a"|2:49151:`; strings.Join(got, "|") != want {
		t.Fatalf("clipboard_written = %q, want %q", strings.Join(got, "|"), want)
	}
	var r struct {
		ID    int    `json:"id"`
		Data  string `json:"data"`
		Total int    `json:"total"`
		EOF   bool   `json:"eof"`
	}
	c.bm(sid, bid, "clipboard_read", map[string]any{"max_bytes": 5}, &r)
	if r.ID != 2 || r.Data != "yyyyy" || r.Total != 49151 || r.EOF {
		t.Fatalf("clipboard_read = %+v", r)
	}
	c.bm(sid, bid, "clipboard_read", map[string]any{"id": 1}, &r)
	if r.Data != "a" || !r.EOF {
		t.Fatalf("clipboard_read 1 = %+v", r)
	}
}

// covers: TERM-INPUT-001
func TestInputMode(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, bid := oneBlock(t, c, "im", "/bin/sh", "-c", `read x; stty -echo -icanon -isig; exec sleep 60`)
	var m struct{ Echo, Canonical, Signals bool }
	c.bm(sid, bid, "input_mode", nil, &m)
	if !m.Echo || !m.Canonical || !m.Signals {
		t.Fatalf("input_mode at start = %+v", m)
	}
	c.bm(sid, bid, "write", map[string]any{"data": "\n"}, nil)
	waitFor(t, 5*time.Second, "stty", func() bool {
		c.bm(sid, bid, "input_mode", nil, &m)
		return !m.Echo && !m.Canonical && !m.Signals
	})
}

// covers: TERM-THEME-001
func TestSetThemeValidation(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, bid := oneBlock(t, c, "theme", "/bin/sh", "-c", "exec sleep 60")
	for _, tc := range []struct {
		args map[string]any
		msg  string
	}{
		{map[string]any{"background": "zzz"}, `background color "zzz" must be #RRGGBB or RRGGBB`},
		{map[string]any{"foreground": "#12345"}, `foreground color "#12345" must be #RRGGBB or RRGGBB`},
		{map[string]any{"palette": []string{"300=#ffffff"}}, `palette index "300" must be 0-255`},
		{map[string]any{"palette": []string{"a=#ffffff"}}, `palette index "a" must be 0-255`},
		{map[string]any{"palette": []string{"1=fff"}}, `palette color "fff" must be #RRGGBB or RRGGBB`},
		{map[string]any{"palette": []string{"1=#ffffff=3"}}, `palette color "#ffffff=3" must be #RRGGBB or RRGGBB`},
		{map[string]any{"palette": []string{"x"}}, `palette entry "x" must use index=color`},
		{map[string]any{"scheme": "blue"}, `scheme "blue" must be "light" or "dark"`},
	} {
		if code, msg := c.bmErr(sid, bid, "set_theme", tc.args); code != "bad_request" || msg != tc.msg {
			t.Errorf("set_theme %v: %s %q, want %q", tc.args, code, msg, tc.msg)
		}
	}
	c.bm(sid, bid, "set_theme", map[string]any{"background": "#011627", "foreground": "d6deeb", "cursor": "ABCDEF",
		"palette": []string{"1=#ef5350", " 2 = #00ff00"}, "scheme": "light"}, nil)
	var out struct {
		Content string `json:"content"`
	}
	c.bm(sid, bid, "format", map[string]any{"format": "vt", "extra_palette": true}, &out)
	if !strings.Contains(out.Content, "\x1b]4;1;rgb:ef/53/50\x1b\\\x1b]4;2;rgb:00/ff/00\x1b\\") {
		t.Fatalf("palette not applied: %q", out.Content[:120])
	}
}

// covers: TERM-CLEAR-001, TERM-RESET-001, TERM-MODES-001
func TestClearAndReset(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, bid := oneBlock(t, c, "clr", "/bin/sh", "-c",
		`i=1; while [ $i -le 30 ]; do echo L$i; i=$((i+1)); done; printf '\033[?2004h\033[5;3H'; exec sleep 60`)
	var out struct {
		Content string `json:"content"`
	}
	waitFor(t, 5*time.Second, "the output", func() bool {
		c.bm(sid, bid, "format", nil, &out)
		return strings.HasSuffix(out.Content, "L30")
	})
	c.bm(sid, bid, "clear", nil, nil)
	c.bm(sid, bid, "format", map[string]any{"format": "vt", "extra_cursor": true}, &out)
	if !strings.HasPrefix(out.Content, "L12\r\nL13\r\n") || !strings.HasSuffix(out.Content, "\x1b[1;3H") {
		t.Fatalf("after clear: %q", out.Content)
	}
	var modes struct {
		Screen string `json:"screen"`
		Modes  []struct {
			Name string `json:"name"`
			Set  bool   `json:"set"`
		} `json:"modes"`
	}
	c.bm(sid, bid, "modes", nil, &modes)
	paste := false
	for _, m := range modes.Modes {
		if m.Name == "bracketed_paste" {
			paste = m.Set
		}
	}
	if modes.Screen != "primary" || !paste {
		t.Fatalf("modes = %+v", modes)
	}
	c.bm(sid, bid, "reset", nil, nil)
	c.bm(sid, bid, "format", nil, &out)
	if out.Content != "" {
		t.Fatalf("after reset: %q", out.Content)
	}
	c.bm(sid, bid, "modes", nil, &modes)
	for _, m := range modes.Modes {
		if m.Name == "bracketed_paste" && m.Set {
			t.Fatal("reset kept bracketed paste")
		}
	}
	// In the alternate screen, clear changes nothing.
	sid, bid = oneBlock(t, c, "alt", "/bin/sh", "-c", `printf 'abc\033[?1049hALT'; exec sleep 60`)
	waitFor(t, 5*time.Second, "the output", func() bool {
		c.bm(sid, bid, "format", nil, &out)
		return strings.Contains(out.Content, "ALT")
	})
	c.bm(sid, bid, "clear", nil, nil)
	c.bm(sid, bid, "format", nil, &out)
	if out.Content != "   ALT" {
		t.Fatalf("clear in the alternate screen: %q", out.Content)
	}
}

// covers: TERM-PORTS-001, TERM-PORTS-002
func TestPorts(t *testing.T) {
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("perl is needed to listen on a port")
	}
	ts := startServer(t, nil)
	c := dial(t, ts)
	c.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)
	sid, bid := oneBlock(t, c, "ports", perl, "-MIO::Socket::INET", "-e",
		`$s=IO::Socket::INET->new(Listen=>5,LocalAddr=>"127.0.0.1",LocalPort=>0) or die; print "port ", $s->sockport, "\n"; sleep 600`)
	type portsReply struct {
		Status string `json:"status"`
		Ports  []struct {
			Port      int    `json:"port"`
			Address   string `json:"address"`
			Protocol  string `json:"protocol"`
			FirstSeen string `json:"first_seen_at"`
			PID       int    `json:"pid"`
		} `json:"ports"`
		Processes []ProcInfo `json:"processes"`
	}
	var r portsReply
	waitFor(t, 10*time.Second, "the listening port", func() bool {
		c.bm(sid, bid, "ports", nil, &r)
		return len(r.Ports) == 1
	})
	p := r.Ports[0]
	if r.Status != "ok" || p.Address != "127.0.0.1" || p.Protocol != "tcp" || p.Port == 0 || len(r.Processes) != 1 || r.Processes[0].PID != p.PID {
		t.Fatalf("ports = %+v", r)
	}
	if _, err := time.Parse(time.RFC3339, p.FirstSeen); err != nil || !strings.HasSuffix(p.FirstSeen, "Z") {
		t.Fatalf("first_seen_at = %q", p.FirstSeen)
	}
	c.until(5*time.Second, func(e event) bool { return e.Type == "block_event" && e.Name == "ports_changed" })
	// Once the program has exited, ports are unsupported.
	c.call("block.close", map[string]any{"session_id": sid, "block_id": bid}, nil)
}

// covers: TERM-PORTS-001
func TestPortHelpers(t *testing.T) {
	table := []procEntry{
		{pid: 10, ppid: 1, tty: 5}, {pid: 11, ppid: 10, tty: 5}, {pid: 12, ppid: 11, tty: -1},
		{pid: 20, ppid: 1, tty: 5}, {pid: 30, ppid: 1, tty: 7},
	}
	if got := blockPIDs(10, table); len(got) != 4 || got[0] != 10 || got[3] != 20 {
		t.Fatalf("blockPIDs = %v", got)
	}
	for in, want := range map[string]string{
		"127.0.0.1": "127.0.0.1", "::ffff:127.0.0.1": "127.0.0.1", "::": "::", "::1": "::1",
		"fe80::1%7": "fe80::1%7", "0.0.0.0": "0.0.0.0",
	} {
		if got := normalizeAddress(in); got != want {
			t.Errorf("normalizeAddress(%q) = %q, want %q", in, got, want)
		}
	}
}
