// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/bbotella/NemoTerminal/internal/tui/input"
	"github.com/bbotella/NemoTerminal/internal/vt"
)

// Scroll mode, search, selection and copying (TUI-SCROLL-001, -002,
// TUI-COPY-001). Entering the mode fetches the pane's history from the
// server once (block.method format, vt) into an engine of its own and
// freezes the pane's view on it; output that keeps arriving shows when
// the mode ends, and is marked meanwhile. Its keys are bindings in the
// keymap mode "scroll".

// maxOSC52 is the longest clipboard write (base64 bytes) sent to the
// outer terminal; many drop longer ones.
var maxOSC52 = 100000

// ScrollMode is the keymap mode scroll mode's keys are bound in.
const ScrollMode = "scroll"

// pos is a place in the history: a row, counted from the oldest, and a
// column.
type pos struct{ line, col int }

func (a pos) before(b pos) bool { return a.line < b.line || (a.line == b.line && a.col < b.col) }

// selection is what is selected: from anchor to head, by kind.
type selection struct {
	kind         string // char, word, line or block
	anchor, head pos
}

type scrollState struct {
	pane       string
	cols, rows int
	eng        vt.Terminal // nil while the history loads
	sc         vt.Scroller
	lines      int
	top        int // the first row shown
	cur        pos // the keyboard cursor
	sel        *selection
	look       scrollLook
	query      string
	back       bool // the search goes backwards
	found      *pos // the match moved to, its first column
	newOutput  bool
	dirty      bool
	onLoad     []func() // what to do once the history is in
	copyOnLoad bool     // a mouse selection ended before the history came
}

// enterScroll starts scroll mode on the focused pane, then runs then once
// the history is in. It does nothing on a pane showing the alternate
// screen, which has no history.
func (u *UI) enterScroll(then func()) {
	if s := u.scroll; s != nil {
		if then != nil {
			if s.eng == nil {
				s.onLoad = append(s.onLoad, then)
			} else {
				then()
			}
		}
		return
	}
	id := u.focused()
	p := u.panes[id]
	if p == nil {
		return
	}
	if p.Modes().AltScreen {
		u.say(u.text("message.alt_screen"))
		return
	}
	cols, rows := p.Size()
	s := &scrollState{pane: id, cols: cols, rows: rows, dirty: true, look: u.scrollLook()}
	if then != nil {
		s.onLoad = append(s.onLoad, then)
	}
	u.scroll = s
	if m := u.router.Matcher(); m != nil {
		m.EnterMode(ScrollMode)
	}
	c, sid := u.st.Conn, u.o.SessionID
	if c == nil {
		u.leaveScroll()
		return
	}
	opts := vt.Options{Cols: cols, Rows: rows, ScrollbackLines: u.cfg.Settings.ScrollbackLines, Engine: u.o.Engine}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		content, err := fetchHistory(ctx, uiEnv{u}, sid, id)
		// Parsing a long history takes a while: here, not on the loop.
		var eng vt.Terminal
		if err == nil {
			eng = vt.New(opts)
			eng.Write(content)
		}
		u.post(func() {
			if u.scroll != s {
				if eng != nil {
					eng.Close()
				}
				return
			}
			if err != nil {
				u.say(u.text("message.history_error", "error", err.Error()))
				u.leaveScroll()
				return
			}
			u.loadScroll(s, eng)
		})
	}()
	u.dirty()
}

// fetchHistory reads a pane's scrollback and screen as VT bytes.
func fetchHistory(ctx context.Context, e Env, sid, id string) ([]byte, error) {
	const chunk = 1 << 20
	var first struct {
		Content string `json:"content"`
		ID      *int   `json:"id"`
		Total   int    `json:"total"`
		EOF     bool   `json:"eof"`
	}
	req := map[string]any{"session_id": sid, "block_id": id, "method": "format",
		"args": map[string]any{"format": "vt", "max_bytes": chunk}}
	if err := e.Call(ctx, "block.method", req, &first); err != nil {
		return nil, err
	}
	out := []byte(first.Content)
	if first.EOF || first.ID == nil {
		return out, nil
	}
	for len(out) < first.Total {
		var part struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		req := map[string]any{"session_id": sid, "block_id": id, "method": "blob_read",
			"args": map[string]any{"id": *first.ID, "offset": len(out), "max_bytes": chunk}}
		if err := e.Call(ctx, "block.method", req, &part); err != nil {
			return nil, err
		}
		if part.Data == "" && !part.EOF {
			return nil, fmt.Errorf("the history stopped at %d of %d bytes", len(out), first.Total)
		}
		out = append(out, part.Data...)
		if part.EOF {
			break
		}
	}
	return out, nil
}

func (u *UI) loadScroll(s *scrollState, eng vt.Terminal) {
	s.eng = eng
	s.sc = vt.ScrollerOf(s.eng)
	s.lines = s.sc.Lines()
	s.top = max(s.lines-s.rows, 0)
	// The cursor starts on the last row with text.
	s.cur = pos{line: s.top}
	s.sc.ViewAt(s.top, s.rows, func(y int, row []vt.Cell) {
		if strings.TrimSpace(cellsText(row)) != "" {
			s.cur.line = s.top + y
		}
	})
	s.dirty = true
	for _, f := range s.onLoad {
		f()
	}
	s.onLoad = nil
	if s.copyOnLoad {
		s.copyOnLoad = false
		u.copySelection(true)
	}
	u.dirty()
}

// leaveScroll ends scroll mode.
func (u *UI) leaveScroll() {
	s := u.scroll
	if s == nil {
		return
	}
	u.scroll = nil
	if m := u.router.Matcher(); m != nil {
		m.ExitMode(ScrollMode)
	}
	if s.eng != nil {
		s.eng.Close()
	}
	u.dirty()
}

// checkScroll ends scroll mode when what it froze is gone: the pane lost
// the focus, closed or changed size, or the keymap left the mode.
func (u *UI) checkScroll() {
	s := u.scroll
	if s == nil {
		return
	}
	p := u.panes[s.pane]
	if p == nil || u.focused() != s.pane {
		u.leaveScroll()
		return
	}
	if c, r := p.Size(); c != s.cols || r != s.rows {
		u.leaveScroll()
		return
	}
	if m := u.router.Matcher(); m != nil && !m.InMode(ScrollMode) {
		u.leaveScroll()
	}
}

// ---- moving ----------------------------------------------------------------

// moveCursor moves the keyboard cursor to line, scrolling to keep it in
// view, and extends the selection.
func (s *scrollState) moveCursor(p pos) {
	p.line = min(max(p.line, 0), max(s.lines-1, 0))
	p.col = min(max(p.col, 0), s.cols-1)
	s.cur = p
	if p.line < s.top {
		s.top = p.line
	}
	if p.line >= s.top+s.rows {
		s.top = p.line - s.rows + 1
	}
	if s.sel != nil {
		s.sel.head = p
	}
	s.dirty = true
}

// scrollBy moves the view by n rows (up is negative), the cursor with it.
func (s *scrollState) scrollBy(n int) {
	maxTop := max(s.lines-s.rows, 0)
	top := min(max(s.top+n, 0), maxTop)
	d := top - s.top
	s.top = top
	s.moveCursor(pos{s.cur.line + d, s.cur.col})
}

func (s *scrollState) atBottom() bool { return s.top >= max(s.lines-s.rows, 0) }

// rowText returns row line's text and, for each rune, its column.
func (s *scrollState) rowText(line int) (string, []int) {
	var text string
	var cols []int
	s.sc.ViewAt(line, 1, func(_ int, row []vt.Cell) { text, cols = cellsTextCols(row) })
	return text, cols
}

func cellsText(row []vt.Cell) string {
	t, _ := cellsTextCols(row)
	return t
}

// cellsTextCols is a row's text, an empty cell a space, and for each rune
// the column it starts in.
func cellsTextCols(row []vt.Cell) (string, []int) {
	var b strings.Builder
	var cols []int
	for x, c := range row {
		if c.Width == 0 {
			continue
		}
		content := c.Content
		if content == "" {
			content = " "
		}
		for range content {
			cols = append(cols, x)
		}
		b.WriteString(content)
	}
	return b.String(), cols
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// wordAt returns the columns of the word around p, or p's alone.
func (s *scrollState) wordAt(p pos) (from, to int) {
	text, cols := s.rowText(p.line)
	rs := []rune(text)
	i := -1
	for k, c := range cols {
		if c <= p.col {
			i = k
		}
	}
	if i < 0 || i >= len(rs) || !isWordRune(rs[i]) {
		return p.col, p.col
	}
	a, b := i, i
	for a > 0 && isWordRune(rs[a-1]) {
		a--
	}
	for b < len(rs)-1 && isWordRune(rs[b+1]) {
		b++
	}
	return cols[a], cols[b]
}

// nextWord finds the start of the next word after p, or of the one
// before when back.
func (s *scrollState) nextWord(p pos, back bool) pos {
	for line, steps := p.line, 0; line >= 0 && line < s.lines && steps < 1000; steps++ {
		text, cols := s.rowText(line)
		rs := []rune(text)
		if back {
			for k := len(rs) - 1; k >= 0; k-- {
				if (line < p.line || cols[k] < p.col) && isWordRune(rs[k]) && (k == 0 || !isWordRune(rs[k-1])) {
					return pos{line, cols[k]}
				}
			}
			line--
		} else {
			for k := range rs {
				if (line > p.line || cols[k] > p.col) && isWordRune(rs[k]) && (k == 0 || !isWordRune(rs[k-1])) {
					return pos{line, cols[k]}
				}
			}
			line++
		}
	}
	return p
}

// lineEnd is the last column with text on line.
func (s *scrollState) lineEnd(line int) int {
	text, cols := s.rowText(line)
	rs := []rune(text)
	for k := len(rs) - 1; k >= 0; k-- {
		if rs[k] != ' ' {
			return cols[k]
		}
	}
	return 0
}

// ---- search ----------------------------------------------------------------

// matchIn finds query in text from rune i on (or before i when back);
// smart case: an upper-case letter in the query makes it exact.
func matchIn(text, query string, i int, back bool) int {
	if query == "" {
		return -1
	}
	if !hasUpper(query) {
		text, query = strings.ToLower(text), strings.ToLower(query)
	}
	rs, qs := []rune(text), []rune(query)
	if back {
		for k := min(i, len(rs)-len(qs)); k >= 0; k-- {
			if runesAt(rs, qs, k) {
				return k
			}
		}
		return -1
	}
	for k := max(i, 0); k+len(qs) <= len(rs); k++ {
		if runesAt(rs, qs, k) {
			return k
		}
	}
	return -1
}

func runesAt(rs, qs []rune, k int) bool {
	for j, q := range qs {
		if rs[k+j] != q {
			return false
		}
	}
	return true
}

func hasUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// search moves to the next match of the query from the cursor, in the
// search's direction (or against it when reverse), wrapping around.
func (s *scrollState) search(reverse bool) bool {
	back := s.back != reverse
	start := s.cur
	for k := 0; k <= s.lines; k++ {
		line := start.line + k
		if back {
			line = start.line - k
		}
		line = ((line % s.lines) + s.lines) % s.lines
		text, cols := s.rowText(line)
		from := 0
		if back {
			from = len([]rune(text))
		}
		if k == 0 {
			// On the cursor's row: after (or before) the cursor.
			i := len(cols)
			for r, c := range cols {
				if c >= start.col {
					i = r
					break
				}
			}
			if back {
				from = i - 1
			} else {
				from = i + 1
			}
		}
		if i := matchIn(text, s.query, from, back); i >= 0 {
			p := pos{line, cols[i]}
			s.found = &p
			s.moveCursor(p)
			// Show it in the middle when it was out of view.
			if line < s.top || line >= s.top+s.rows {
				s.top = min(max(line-s.rows/2, 0), max(s.lines-s.rows, 0))
			}
			return true
		}
	}
	s.found = nil
	return false
}

// ---- selection and copying -------------------------------------------------

// selected reports whether (line, col) is in the selection.
func (s *scrollState) selected(line, col int) bool {
	sel := s.sel
	if sel == nil {
		return false
	}
	a, b := sel.anchor, sel.head
	if b.before(a) {
		a, b = b, a
	}
	switch sel.kind {
	case "line":
		return line >= a.line && line <= b.line
	case "block":
		lo, hi := min(sel.anchor.col, sel.head.col), max(sel.anchor.col, sel.head.col)
		return line >= a.line && line <= b.line && col >= lo && col <= hi
	}
	if line < a.line || line > b.line {
		return false
	}
	return (line > a.line || col >= a.col) && (line < b.line || col <= b.col)
}

// bounds returns the selection's first and last positions, words grown
// to their edges.
func (s *scrollState) bounds() (pos, pos) {
	a, b := s.sel.anchor, s.sel.head
	if b.before(a) {
		a, b = b, a
	}
	if s.sel.kind == "word" {
		a.col, _ = s.wordAt(a)
		_, b.col = s.wordAt(b)
	}
	return a, b
}

// selectionText is the selected text, rows joined by newlines, the
// spaces that end each row dropped.
func (s *scrollState) selectionText() string {
	if s.sel == nil {
		return ""
	}
	a, b := s.bounds()
	var out []string
	for line := a.line; line <= b.line; line++ {
		text, cols := s.rowText(line)
		rs := []rune(text)
		lo, hi := 0, s.cols-1
		switch s.sel.kind {
		case "line":
		case "block":
			lo, hi = min(s.sel.anchor.col, s.sel.head.col), max(s.sel.anchor.col, s.sel.head.col)
		default:
			if line == a.line {
				lo = a.col
			}
			if line == b.line {
				hi = b.col
			}
		}
		var row strings.Builder
		for k, r := range rs {
			if cols[k] >= lo && cols[k] <= hi {
				row.WriteRune(r)
			}
		}
		out = append(out, strings.TrimRight(row.String(), " "))
	}
	return strings.Join(out, "\n")
}

// copySelection copies the selection to the outer terminal's clipboard
// (OSC 52) and the UI's own buffer, then leaves scroll mode unless stay.
func (u *UI) copySelection(stay bool) {
	s := u.scroll
	if s == nil {
		return
	}
	if s.eng == nil {
		s.copyOnLoad = true
		return
	}
	text := s.selectionText()
	if text == "" {
		u.say(u.text("message.nothing_selected"))
		return
	}
	u.clip = text
	n := len([]rune(text))
	if u.cfg.Settings.CopyToClipboard {
		if base64.StdEncoding.EncodedLen(len(text)) > maxOSC52 {
			// Terminals drop clipboard writes this long: keep it for
			// ui.paste and say so.
			u.say(u.text("message.copied_local", "count", fmt.Sprint(n)))
			if !stay {
				u.leaveScroll()
			} else {
				s.dirty = true
				u.dirty()
			}
			return
		}
		io.WriteString(u.o.Out, "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte(text))+"\x07")
	}
	if n == 1 {
		u.say(u.text("message.copied_one"))
	} else {
		u.say(u.text("message.copied", "count", fmt.Sprint(n)))
	}
	if stay {
		s.dirty = true
		u.dirty()
		return
	}
	u.leaveScroll()
}

// pasteClip pastes the UI's own buffer into the focused pane.
func (u *UI) pasteClip() {
	if u.clip == "" {
		u.say(u.text("message.nothing_copied"))
		return
	}
	if p := u.panes[u.focused()]; p != nil {
		p.Input(input.PasteBytes([]byte(u.clip), p.Modes().BracketedPaste))
	}
}

// ---- drawing ---------------------------------------------------------------

// scrollLook is how scroll mode marks what it shows.
type scrollLook struct {
	match, found, position uv.Style
	label                  func(offset, total int, newOutput bool) string
}

func (u *UI) scrollLook() scrollLook {
	t := u.cfg.Theme
	return scrollLook{match: t["scroll_match"], found: t["scroll_current_match"], position: t["scroll_position"],
		label: func(offset, total int, newOutput bool) string {
			name := "scroll.position"
			if newOutput {
				name = "scroll.new_output"
			}
			return u.text(name, "offset", fmt.Sprint(offset), "total", fmt.Sprint(total))
		}}
}

// View draws the frozen history, as a pane would (draw.Source).
func (s *scrollState) View(all bool, f func(y int, row []vt.Cell)) vt.Cursor {
	if !all && !s.dirty {
		return s.cursor()
	}
	s.dirty = false
	buf := make([]vt.Cell, s.cols)
	shown := 0
	s.sc.ViewAt(s.top, s.rows, func(y int, row []vt.Cell) {
		copy(buf, row)
		s.mark(s.top+y, buf)
		if y == 0 {
			s.position(buf)
		}
		f(y, buf)
		shown = y + 1
	})
	for y := shown; y < s.rows; y++ {
		for x := range buf {
			buf[x] = uv.EmptyCell
		}
		f(y, buf)
	}
	return s.cursor()
}

func (s *scrollState) cursor() vt.Cursor {
	return vt.Cursor{X: s.cur.col, Y: s.cur.line - s.top, Visible: s.cur.line >= s.top && s.cur.line < s.top+s.rows}
}

// mark styles the selection and the search's matches on a row.
func (s *scrollState) mark(line int, row []vt.Cell) {
	if s.query != "" {
		text, cols := cellsTextCols(row)
		n := len([]rune(s.query))
		for i := matchIn(text, s.query, 0, false); i >= 0; i = matchIn(text, s.query, i+1, false) {
			st := s.look.match
			if s.found != nil && s.found.line == line && s.found.col == cols[i] {
				st = s.look.found
			}
			for k := i; k < i+n && k < len(cols); k++ {
				row[cols[k]].Style = st
			}
		}
	}
	if s.sel != nil {
		var a, b pos
		if s.sel.kind == "word" {
			a, b = s.bounds()
		}
		for x := range row {
			in := s.selected(line, x)
			if s.sel.kind == "word" {
				in = (line > a.line || (line == a.line && x >= a.col)) && (line < b.line || (line == b.line && x <= b.col))
			}
			if in {
				row[x].Style.Attrs |= uv.AttrReverse
			}
		}
	}
}

// position writes where the view is, against the top right corner: rows
// from the bottom and how many there are, and + when output came since.
func (s *scrollState) position(row []vt.Cell) {
	total := max(s.lines-s.rows, 0)
	label := []rune(s.look.label(total-s.top, total, s.newOutput))
	if len(label) > len(row) || len(label) == 0 {
		return
	}
	for i, r := range label {
		row[len(row)-len(label)+i] = uv.Cell{Content: string(r), Width: 1, Style: s.look.position}
	}
}

// ---- actions ---------------------------------------------------------------

// scrollAction runs one of scroll mode's actions; it reports whether name
// is one.
func (u *UI) scrollAction(name string, args json.RawMessage) bool {
	var a struct {
		Lines int     `json:"lines"`
		Pages float64 `json:"pages"`
		Kind  string  `json:"kind"`
		Stay  bool    `json:"stay"`
	}
	_ = json.Unmarshal(args, &a)
	if a.Lines <= 0 {
		a.Lines = 1
	}
	if a.Pages <= 0 {
		a.Pages = 1
	}
	in := func(f func(s *scrollState)) {
		// Outside the mode, the moving actions enter it first.
		u.enterScroll(func() {
			if s := u.scroll; s != nil {
				f(s)
				s.dirty = true
				u.dirty()
			}
		})
	}
	only := func(f func(s *scrollState)) {
		if s := u.scroll; s != nil && s.eng != nil {
			f(s)
			s.dirty = true
			u.dirty()
		}
	}
	page := func(s *scrollState) int { return max(int(float64(s.rows)*a.Pages), 1) }
	switch name {
	case "ui.scroll_mode":
		u.enterScroll(nil)
	case "ui.scroll_exit":
		u.leaveScroll()
	case "ui.scroll_up":
		in(func(s *scrollState) { s.moveCursor(pos{s.cur.line - a.Lines, s.cur.col}) })
	case "ui.scroll_down":
		only(func(s *scrollState) {
			if s.cur.line >= s.lines-1 && s.atBottom() {
				u.leaveScroll()
				return
			}
			s.moveCursor(pos{s.cur.line + a.Lines, s.cur.col})
		})
	case "ui.scroll_page_up":
		in(func(s *scrollState) { s.scrollBy(-page(s)) })
	case "ui.scroll_page_down":
		only(func(s *scrollState) {
			if s.atBottom() {
				u.leaveScroll()
				return
			}
			s.scrollBy(page(s))
		})
	case "ui.scroll_top":
		in(func(s *scrollState) { s.moveCursor(pos{0, 0}) })
	case "ui.scroll_bottom":
		only(func(s *scrollState) { s.moveCursor(pos{s.lines - 1, 0}) })
	case "ui.cursor_left":
		only(func(s *scrollState) { s.moveCursor(pos{s.cur.line, s.cur.col - 1}) })
	case "ui.cursor_right":
		only(func(s *scrollState) { s.moveCursor(pos{s.cur.line, s.cur.col + 1}) })
	case "ui.cursor_line_start":
		only(func(s *scrollState) { s.moveCursor(pos{s.cur.line, 0}) })
	case "ui.cursor_line_end":
		only(func(s *scrollState) { s.moveCursor(pos{s.cur.line, s.lineEnd(s.cur.line)}) })
	case "ui.cursor_word_next":
		only(func(s *scrollState) { s.moveCursor(s.nextWord(s.cur, false)) })
	case "ui.cursor_word_previous":
		only(func(s *scrollState) { s.moveCursor(s.nextWord(s.cur, true)) })
	case "ui.search_forward", "ui.search_backward":
		back := name == "ui.search_backward"
		in(func(s *scrollState) {
			title := u.text(map[bool]string{false: "prompt.search_down", true: "prompt.search_up"}[back])
			u.askText(title, s.query, func(q string) {
				if u.scroll != s || q == "" {
					return
				}
				s.query, s.back = q, back
				if !s.search(false) {
					u.say(u.text("message.not_found", "query", q))
				}
				s.dirty = true
				u.dirty()
			})
		})
	case "ui.search_next", "ui.search_previous":
		only(func(s *scrollState) {
			if s.query != "" && !s.search(name == "ui.search_previous") {
				u.say(u.text("message.not_found", "query", s.query))
			}
		})
	case "ui.select":
		only(func(s *scrollState) {
			kind := a.Kind
			if kind == "" {
				kind = "char"
			}
			if s.sel != nil && s.sel.kind == kind {
				s.sel = nil
				return
			}
			if s.sel != nil {
				s.sel.kind = kind
				return
			}
			s.sel = &selection{kind: kind, anchor: s.cur, head: s.cur}
		})
	case "ui.copy":
		if u.scroll != nil {
			u.copySelection(a.Stay)
		}
	case "ui.paste":
		u.pasteClip()
	default:
		return false
	}
	return true
}

// askText shows a prompt; done gets the answer on the loop, at once.
func (u *UI) askText(title, initial string, done func(string)) {
	u.finder = nil
	u.prompt = u.newPrompt(title, initial)
	u.prompt.onLoop = done
	u.router.SetMatching(false)
	u.dirty()
}
