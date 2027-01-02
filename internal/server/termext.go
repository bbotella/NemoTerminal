// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/base64"
	"encoding/json"
	"image/color"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/internal/osc/status"
	"github.com/bbotella/NemoTerminal/internal/persist"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Terminal block methods beyond write, process and resize: format and the
// results it leaves for blob_read, the reported directory and title, the
// clipboard, input modes, the theme, clear and reset (feature 007).

// Reply limits (TERM-FORMAT-002, TERM-BLOB-001). Sizes are counted as the
// text would be once encoded as a JSON string.
const (
	maxReadBytes     = 983040   // 960 KiB
	defaultReadBytes = 49152    // 48 KiB
	keptResults      = 4        // per block (observed)
	keptBytes        = 64 << 20 // per block and store, TERM-BLOB-002 (nemo-choice)
	resultLifetime   = 5 * time.Minute
	clipLifetime     = time.Minute
	maxClipEventText = 49152 // a copy larger than this, as a JSON string, is sent without its text
)

// formatLimit bounds what a paged format renders (TERM-FORMAT-008). Tests
// lower it.
var formatLimit = vt.MaxFormatBytes

// termExt holds a terminal block's state for these methods.
type termExt struct {
	mu         sync.Mutex
	pwd        string
	pwdOwner   any
	pwdSet     bool
	title      string
	titleOwner any
	blobs      resultStore
	clips      resultStore
	ports      portsState
}

// resultStore keeps a block's newest results for paged reads
// (TERM-BLOB-002, TERM-CLIP-002): at most keptResults of them, and only as
// many of the newest as fit in keptBytes, the newest always kept. IDs count
// from 1 per block.
type resultStore struct {
	next  int
	items []storedResult
	bytes int
}

type storedResult struct {
	id   int
	data string
	at   time.Time
}

func (r *resultStore) add(data string, now time.Time) int {
	r.next++
	r.items = append(r.items, storedResult{r.next, data, now})
	r.bytes += len(data)
	drop := 0
	for len(r.items)-drop > 1 && (len(r.items)-drop > keptResults || r.bytes > keptBytes) {
		r.bytes -= len(r.items[drop].data)
		drop++
	}
	if drop > 0 {
		// Copy, so the dropped results can be freed.
		r.items = append([]storedResult(nil), r.items[drop:]...)
	}
	return r.next
}

// get returns result id, or the newest one for id 0.
func (r *resultStore) get(id int, now time.Time, ttl time.Duration) (storedResult, bool) {
	live := r.items[:0]
	for _, it := range r.items {
		if now.Sub(it.at) < ttl {
			live = append(live, it)
		} else {
			r.bytes -= len(it.data)
		}
	}
	clear(r.items[len(live):])
	r.items = live
	if id == 0 {
		if len(live) == 0 {
			return storedResult{}, false
		}
		return live[len(live)-1], true
	}
	for _, it := range live {
		if it.id == id {
			return it, true
		}
	}
	return storedResult{}, false
}

// jsonCharCost returns the size of the character at s[i] once encoded in a
// JSON string, as the reference counts it, and its length in bytes.
func jsonCharCost(s string, i int) (cost, n int) {
	c := s[i]
	if c < utf8.RuneSelf {
		switch {
		case c == '"' || c == '\\' || c == '\n' || c == '\r' || c == '\t' || c == '\b' || c == '\f':
			return 2, 1
		case c < 0x20 || c == '<' || c == '>' || c == '&':
			return 6, 1
		}
		return 1, 1
	}
	r, size := utf8.DecodeRuneInString(s[i:])
	switch {
	case r == utf8.RuneError && size == 1:
		return 1, 1 // a byte that is not a character on its own
	case r == ' ' || r == ' ':
		return 6, size
	}
	return size, size
}

// cutJSON returns the end of the part of s from offset whose JSON-escaped
// size is at most max. It never ends inside a character and always takes at
// least one character, so paging moves forward (TERM-FORMAT-002).
func cutJSON(s string, offset, max int) int {
	end, used := offset, 0
	for end < len(s) {
		cost, n := jsonCharCost(s, end)
		if used+cost > max && end > offset {
			break
		}
		used += cost
		end += n
	}
	return end
}

// readLimit applies the default and the cap to a request's max_bytes.
func readLimit(n int) int {
	if n <= 0 {
		return defaultReadBytes
	}
	return min(n, maxReadBytes)
}

type formatArgs struct {
	Area     *vt.Area `json:"area"`
	Format   string   `json:"format"`
	Trim     bool     `json:"trim"`
	Unwrap   bool     `json:"unwrap"`
	MaxBytes int      `json:"max_bytes"`
}

type readArgs struct {
	ID       *int `json:"id"`
	Offset   int  `json:"offset"`
	MaxBytes int  `json:"max_bytes"`
}

// termMethod answers the terminal block methods of this file; ok is false
// for any other method.
func (t *termBlock) termMethod(method string, raw json.RawMessage) (out any, perr *proto.Error, ok bool) {
	switch method {
	case "format":
		out, perr = t.mFormat(raw)
	case "blob_read":
		out, perr = t.mRead(raw, &t.ext.blobs, resultLifetime, "result", "no result is stored")
	case "clipboard_read":
		out, perr = t.mRead(raw, &t.ext.clips, clipLifetime, "clipboard write", "no clipboard write is stored")
	case "pwd":
		out = t.mPwd()
	case "title":
		out = t.mTitle()
	case "modes":
		screen := "primary"
		if t.vt.AltScreen() {
			screen = "alternate"
		}
		out = o("screen", screen, "modes", t.vt.Modes())
	case "input_mode":
		out, perr = t.inputMode()
	case "set_theme":
		out, perr = t.mSetTheme(raw)
	case "clear":
		t.clear()
		out = o()
	case "reset":
		t.reset()
		out = o()
	case "ports":
		out = t.portsReply(true)
	default:
		return nil, nil, false
	}
	return out, perr, true
}

// mFormat implements TERM-FORMAT-001 and TERM-FORMAT-002.
func (t *termBlock) mFormat(raw json.RawMessage) (any, *proto.Error) {
	var a formatArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.MaxBytes < 0 {
		return nil, proto.Errorf("bad_request", "max_bytes %d is negative", a.MaxBytes)
	}
	switch a.Format {
	case "":
		a.Format = vt.FormatText
	case vt.FormatText, vt.FormatHTML, vt.FormatVT:
	default:
		return nil, proto.Errorf("bad_request", "unknown format %q, want \"text\", \"html\", or \"vt\"", a.Format)
	}
	fo := vt.FormatOptions{Area: a.Area, Format: a.Format, Trim: a.Trim, Unwrap: a.Unwrap}
	if a.Format == vt.FormatVT {
		var flags map[string]json.RawMessage
		_ = json.Unmarshal(raw, &flags)
		for name, bit := range vt.ExtraNames {
			if string(flags[name]) == "true" {
				fo.Extras |= bit
			}
		}
		t.ext.mu.Lock()
		fo.Pwd = t.ext.pwd
		t.ext.mu.Unlock()
	}
	fo.Limit = formatLimit
	if a.MaxBytes == 0 {
		// The whole output in one reply. Its JSON form is at least as long
		// as the text, so rendering stops at the size of a message, and a
		// reply too large for one fails with too_large here or in conn.go
		// (TERM-FORMAT-002), before anything is marshalled.
		fo.Limit = proto.MaxMessageBytes
	}
	content, err := t.vt.Format(fo)
	if err != nil && a.Area != nil && err != vt.ErrTooLarge {
		return nil, proto.Errorf("bad_request", "area: %v", err)
	}
	if a.MaxBytes == 0 {
		if err != nil || jsonSize(content) > proto.MaxMessageBytes {
			return nil, proto.Errorf("too_large", "control response exceeds %d bytes", proto.MaxMessageBytes)
		}
		return o("content", content), nil
	}
	if err != nil {
		// TERM-FORMAT-008.
		return nil, proto.Errorf("too_large", "format output exceeds %d bytes", formatLimit)
	}
	end := cutJSON(content, 0, min(a.MaxBytes, maxReadBytes))
	total := len(content)
	if end == total {
		out := o("content", content)
		if total > 0 {
			out = append(out, kv{"total", total})
		}
		return append(out, kv{"eof", true}), nil
	}
	t.ext.mu.Lock()
	id := t.ext.blobs.add(content, time.Now())
	t.ext.mu.Unlock()
	return o("content", content[:end], "id", id, "total", total), nil
}

// mRead implements blob_read (TERM-BLOB-001) and clipboard_read
// (TERM-CLIP-002).
func (t *termBlock) mRead(raw json.RawMessage, store *resultStore, ttl time.Duration, what, none string) (any, *proto.Error) {
	var a readArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	id := 0
	if a.ID != nil {
		id = *a.ID
	}
	switch {
	case id < 0:
		return nil, proto.Errorf("bad_request", "id %d is negative", id)
	case a.Offset < 0:
		return nil, proto.Errorf("bad_request", "offset %d is negative", a.Offset)
	case a.MaxBytes < 0:
		return nil, proto.Errorf("bad_request", "max_bytes %d is negative", a.MaxBytes)
	}
	t.ext.mu.Lock()
	r, found := store.get(id, time.Now(), ttl)
	t.ext.mu.Unlock()
	if !found {
		if id == 0 {
			return nil, proto.Errorf("not_found", "%s", none)
		}
		return nil, proto.Errorf("not_found", "%s %d", what, id)
	}
	total := len(r.data)
	off := min(a.Offset, total)
	end := cutJSON(r.data, off, readLimit(a.MaxBytes))
	return o("id", r.id, "data", r.data[off:end], "total", total, "eof", end == total), nil
}

// ---- pwd and title (TERM-PWD-001, TERM-TITLE-002) -------------------------

// onPwdReport handles OSC 7 and OSC 1337;CurrentDir. Runs on the read loop.
func (t *termBlock) onPwdReport(pwd string) {
	pwd = strings.ToValidUTF8(pwd, "�")
	owner := t.ownerInfo()
	t.ext.mu.Lock()
	t.ext.pwd, t.ext.pwdOwner, t.ext.pwdSet = pwd, owner, true
	t.ext.mu.Unlock()
	p := o("pwd", pwd)
	if owner != nil {
		p = append(p, kv{"owner", owner})
	}
	t.emitCoalesced("pwd_changed", p)
}

// onTitle records the title the program set, for the title method.
func (t *termBlock) onTitle(title string, owner any) {
	t.ext.mu.Lock()
	t.ext.title, t.ext.titleOwner = title, owner
	t.ext.mu.Unlock()
}

// forgetReported clears the reported directory and title, as a reset does.
func (t *termBlock) forgetReported() {
	t.ext.mu.Lock()
	t.ext.pwd, t.ext.pwdOwner, t.ext.pwdSet = "", nil, false
	t.ext.title, t.ext.titleOwner = "", nil
	t.ext.mu.Unlock()
}

func (t *termBlock) mPwd() obj {
	t.ext.mu.Lock()
	defer t.ext.mu.Unlock()
	out := o()
	if t.ext.pwd != "" {
		out = append(out, kv{"pwd", t.ext.pwd})
	}
	if t.ext.pwdSet && t.ext.pwdOwner != nil {
		out = append(out, kv{"owner", t.ext.pwdOwner})
	}
	return out
}

func (t *termBlock) mTitle() obj {
	t.ext.mu.Lock()
	defer t.ext.mu.Unlock()
	out := o("title", t.ext.title)
	if t.ext.titleOwner != nil {
		out = append(out, kv{"owner", t.ext.titleOwner})
	}
	return out
}

// ---- clipboard (TERM-CLIP-001) ---------------------------------------------

// onClipboard handles OSC 52 with the body after "52;". Runs on the read
// loop.
func (t *termBlock) onClipboard(body []byte) {
	text, ok := parseClipboard(body)
	if !ok {
		return
	}
	t.ext.mu.Lock()
	id := t.ext.clips.add(text, time.Now())
	t.ext.mu.Unlock()
	p := o()
	if jsonSize(text)+2 <= maxClipEventText {
		p = append(p, kv{"text", text})
	}
	p = append(p, kv{"id", id}, kv{"bytes", len(text)})
	t.srv.blockEvent(t.block, "clipboard_written", p)
}

// jsonSize is the size of s once encoded as a JSON string, without quotes.
func jsonSize(s string) int {
	n := 0
	for i := 0; i < len(s); {
		c, l := jsonCharCost(s, i)
		n += c
		i += l
	}
	return n
}

// ---- input modes (TERM-INPUT-001) ------------------------------------------

func (t *termBlock) inputMode() (any, *proto.Error) {
	t.fdMu.RLock()
	defer t.fdMu.RUnlock()
	if t.fdClosed || t.ptmx == nil {
		return nil, proto.Errorf("not_found", "the terminal is closed")
	}
	echo, canon, sig, err := termiosFlags(int(t.ptmx.Fd()))
	if err != nil {
		return nil, proto.Errorf("internal", "reading the terminal's modes: %v", err)
	}
	return o("echo", echo, "canonical", canon, "signals", sig), nil
}

// ---- theme (TERM-THEME-001) ------------------------------------------------

func parseHexColor(s string) (color.Color, bool) {
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return nil, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return nil, false
	}
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xff}, true
}

func (t *termBlock) mSetTheme(raw json.RawMessage) (any, *proto.Error) {
	var a persist.Theme
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if err := t.applyTheme(&a); err != nil {
		return nil, err
	}
	t.srv.requestSave()
	return o(), nil
}

func (t *termBlock) applyTheme(a *persist.Theme) *proto.Error {
	th, err := parseTheme(a.Background, a.Foreground, a.Cursor, a.Palette, a.Scheme)
	if err != nil {
		return err
	}
	t.themeMu.Lock()
	defer t.themeMu.Unlock()
	t.vt.SetTheme(th)
	t.theme.Store(a)
	return nil
}

func parseTheme(bg, fg, cur string, palette []string, scheme string) (vt.Theme, *proto.Error) {
	var th vt.Theme
	for _, c := range []struct {
		name, val string
		dst       *color.Color
	}{{"background", bg, &th.Background}, {"foreground", fg, &th.Foreground}, {"cursor", cur, &th.Cursor}} {
		if c.val == "" {
			continue
		}
		col, ok := parseHexColor(c.val)
		if !ok {
			return th, proto.Errorf("bad_request", "%s color %q must be #RRGGBB or RRGGBB", c.name, c.val)
		}
		*c.dst = col
	}
	for _, e := range palette {
		idx, val, found := strings.Cut(e, "=")
		if !found {
			return th, proto.Errorf("bad_request", "palette entry %q must use index=color", e)
		}
		idx, val = strings.TrimSpace(idx), strings.TrimSpace(val)
		i, err := strconv.Atoi(idx)
		if err != nil || i < 0 || i > 255 {
			return th, proto.Errorf("bad_request", "palette index %q must be 0-255", idx)
		}
		col, ok := parseHexColor(val)
		if !ok {
			return th, proto.Errorf("bad_request", "palette color %q must be #RRGGBB or RRGGBB", val)
		}
		if th.Palette == nil {
			th.Palette = map[int]color.Color{}
		}
		th.Palette[i] = col
	}
	switch scheme {
	case "", "light", "dark":
		th.Scheme = scheme
	default:
		return th, proto.Errorf("bad_request", "scheme %q must be \"light\" or \"dark\"", scheme)
	}
	return th, nil
}

// ---- clear and reset (TERM-CLEAR-001, TERM-RESET-001) ---------------------

// inject feeds bytes to the emulator as if the program had written them,
// and to attached clients, so that their screens change the same way.
func (t *termBlock) inject(build func() []byte) {
	t.outMu.Lock()
	defer t.outMu.Unlock()
	p := build()
	if len(p) == 0 {
		return
	}
	_, _ = t.vt.Write(p)
	t.fanout(p)
}

func (t *termBlock) clear() {
	t.inject(func() []byte { return clearScreen(t.vt.ClearSequence()) })
}

// A scrollback erase leaves graphics placements and image data behind.
// Delete both in the same terminal write, without asking for a reply.
func clearScreen(seq []byte) []byte { return append(seq, "\x1b_Ga=d,d=A,q=2\x1b\\"...) }

func (t *termBlock) reset() {
	// RIS: the emulator's full reset, which drops the scrollback too.
	t.inject(func() []byte { return []byte("\x1bc") })
	t.forgetReported()
	// The program's status records go too, as for a RIS it prints
	// (STATUS-EVT-002, observed).
	t.statusDrop(func(s *status.Store) []string { return s.Reset() }, "reset")
}

// parseClipboard decodes an OSC 52 body ("SELECTION;BASE64"). Only a write
// to one selection (c, p, q, s or 0-7, or none) is taken; queries, several
// selections at once, empty and malformed data are ignored (observed).
func parseClipboard(body []byte) (string, bool) {
	sel, data, ok := strings.Cut(string(body), ";")
	if !ok || len(sel) > 1 || (sel != "" && !strings.Contains("cpqs01234567", sel)) {
		return "", false
	}
	if data == "" || data == "?" {
		return "", false
	}
	dec, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		if dec, err = base64.RawStdEncoding.DecodeString(data); err != nil {
			return "", false
		}
	}
	if len(dec) == 0 {
		return "", false
	}
	return string(dec), true
}
