// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	lua "github.com/yuin/gopher-lua"
)

// Widgets outlive a draw callback. Keep their viewport and cursor in Go,
// independent of the options table used to construct them.
type textState struct {
	data                *lua.LTable
	kind                string
	cursor, top, height int
	cut                 string
}

func (s *textState) text() string { return stringField(s.data, "text") }

func (s *textState) setText(text string) {
	if s.kind == "field" {
		text = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, text)
	}
	s.data.RawSetString("text", lua.LString(text))
	s.cursor = utf8.RuneCountInString(text)
}

func textWidget(L *lua.LState, kind string, opt *lua.LTable) *lua.LUserData {
	s := &textState{data: L.NewTable(), kind: kind, height: 10}
	s.setText("")
	if v := opt.RawGetString("text"); v != lua.LNil {
		s.setText(widgetString(L, v))
	}
	if kind == "text_view" {
		for _, key := range []string{"wrap", "line_numbers"} {
			v := opt.RawGetString(key)
			if v == lua.LNil {
				v = lua.LBool(key == "wrap")
			}
			if v != lua.LTrue && v != lua.LFalse {
				L.RaiseError("%s requires a boolean", key)
			}
			s.data.RawSetString(key, v)
		}
	}
	methods := map[string]lua.LGFunction{
		"key": func(L *lua.LState) int {
			e := L.CheckTable(2)
			key := stringField(e, "key")
			var used bool
			if kind == "text_view" {
				used = s.scrollKey(key)
			} else {
				used = s.edit(key, stringField(e, "text"))
			}
			L.Push(lua.LBool(used))
			return 1
		},
	}
	if kind == "field" {
		methods["insert"] = func(L *lua.LState) int {
			s.edit("", L.CheckString(2))
			return 0
		}
	} else {
		methods["scroll"] = func(L *lua.LState) int {
			s.top = max(0, s.top+L.CheckInt(2))
			return 0
		}
	}
	u := widgetValue(L, kind, s.data, methods)
	u.Value.(*widget).textState = s
	mt := L.GetMetatable(u).(*lua.LTable)
	mt.RawSetString("__newindex", L.NewFunction(func(L *lua.LState) int {
		k, v := L.CheckString(2), L.Get(3)
		switch {
		case k == "text":
			s.setText(widgetString(L, v))
		case kind == "text_view" && (k == "wrap" || k == "line_numbers"):
			s.data.RawSetString(k, lua.LBool(L.CheckBool(3)))
		default:
			L.RaiseError("%s has no editable field %q", kind, k)
		}
		return 0
	}))
	return u
}

func widgetString(L *lua.LState, v lua.LValue) string {
	if v.Type() != lua.LTNumber && v.Type() != lua.LTString {
		L.RaiseError("expected text")
	}
	if len(v.String()) > maxRepBytes {
		L.RaiseError("widget text is too large")
	}
	return v.String()
}

func (s *textState) scrollKey(key string) bool {
	switch key {
	case "up":
		s.top--
	case "down":
		s.top++
	case "page_up", "pgup":
		s.top -= max(1, s.height-1)
	case "page_down", "pgdown":
		s.top += max(1, s.height-1)
	case "ctrl+u":
		s.top -= max(1, s.height/2)
	case "ctrl+d":
		s.top += max(1, s.height/2)
	case "home", "ctrl+home":
		s.top = 0
	case "end", "ctrl+end":
		s.top = maxRepBytes
	default:
		return false
	}
	s.top = max(0, s.top)
	return true
}

func (s *textState) edit(key, insert string) bool {
	chars := []rune(s.text())
	p := min(s.cursor, len(chars))
	before := func() int {
		i := p
		for i > 0 && unicode.IsSpace(chars[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(chars[i-1]) {
			i--
		}
		return i
	}
	after := func() int {
		i := p
		for i < len(chars) && unicode.IsSpace(chars[i]) {
			i++
		}
		for i < len(chars) && !unicode.IsSpace(chars[i]) {
			i++
		}
		return i
	}
	remove := func(i, j int, save bool) {
		if save && j > i {
			s.cut = string(chars[i:j])
		}
		chars = slices.Delete(chars, i, j)
		p = i
	}
	switch key {
	case "left", "ctrl+b":
		p = max(0, p-1)
	case "right", "ctrl+f":
		p = min(len(chars), p+1)
	case "home", "ctrl+a":
		p = 0
	case "end", "ctrl+e":
		p = len(chars)
	case "ctrl+left", "alt+left", "alt+b":
		p = before()
	case "ctrl+right", "alt+right", "alt+f":
		p = after()
	case "ctrl+h", "backspace":
		remove(max(0, p-1), p, false)
	case "delete", "ctrl+d":
		remove(p, min(len(chars), p+1), false)
	case "ctrl+u":
		remove(0, p, true)
	case "ctrl+k":
		remove(p, len(chars), true)
	case "ctrl+w", "alt+backspace":
		remove(before(), p, true)
	case "alt+d":
		remove(p, after(), true)
	default:
		if key == "ctrl+y" {
			insert = s.cut
		} else if insert == "" {
			return false
		}
		if len(s.text())+len(insert) > maxRepBytes {
			return false
		}
		insert = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, insert)
		chars = slices.Insert(chars, p, []rune(insert)...)
		p += utf8.RuneCountInString(insert)
	}
	s.data.RawSetString("text", lua.LString(string(chars)))
	s.cursor = p
	return true
}

func (s *textState) draw(w, h int, put func(int, int, string)) {
	if h < 1 || w < 1 {
		return
	}
	s.height = h
	if s.kind == "field" {
		text := s.text()
		prefix := string([]rune(text)[:s.cursor])
		visible := max(0, ansi.StringWidth(prefix)-w+1)
		put(1, 1, ansi.Cut(text, visible, visible+w))
		return
	}
	lines := strings.Split(s.text(), "\n")
	numbers := s.data.RawGetString("line_numbers") == lua.LTrue
	numberWidth := 0
	if numbers {
		numberWidth = max(3, len(strconv.Itoa(len(lines)))) + 1
	}
	var rows []string
	wrap := s.data.RawGetString("wrap") == lua.LTrue
	for i, line := range lines {
		if wrap {
			line = ansi.Wrap(safeFrameText(line), max(1, w-numberWidth), "")
		}
		for j, part := range strings.Split(line, "\n") {
			if numbers {
				n := ""
				if j == 0 {
					n = strconv.Itoa(i + 1)
				}
				part = strings.Repeat(" ", numberWidth-1-len(n)) + n + " " + part
			}
			rows = append(rows, part)
		}
	}
	s.top = max(0, min(s.top, len(rows)-h))
	for i := s.top; i < min(s.top+h, len(rows)); i++ {
		put(1, i-s.top+1, rows[i])
	}
}
