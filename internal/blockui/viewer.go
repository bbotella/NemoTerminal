// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"bytes"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/charmbracelet/x/ansi"
)

type Viewer struct {
	Items                                       []Item
	Index                                       int
	Filter                                      string
	Navigator, Inspector, Wrap, Numbers, Header bool
	file                                        Item
	data                                        []byte
	truncated                                   bool
	views                                       []string
	view, previous                              string
	lines                                       []string
	offset, left, height, width                 int
	contents                                    *collection
	parent                                      *Viewer
	child, lastChild                            int
	matches                                     []int
	preview                                     image.Image
}

func (n *Viewer) prepare(item Item, data []byte, more bool) {
	n.file, n.Numbers, n.Header = item, true, true
	if item.Kind == "directory" {
		n.views = []string{"folder", "info"}
	} else {
		n.data, n.truncated = data, more
		text := utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
		if !more {
			if strings.HasPrefix(item.MIME, "image/") {
				// Decode only after checking dimensions, independent of file size.
				if cfg, _, e := image.DecodeConfig(bytes.NewReader(data)); e == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 12_000_000/cfg.Height {
					if im, _, e := image.Decode(bytes.NewReader(data)); e == nil {
						n.preview = im
						n.views = append(n.views, "image")
					}
				}
			}
			switch strings.ToLower(filepath.Ext(item.Name)) {
			case ".csv", ".tsv":
				n.views = append(n.views, "table")
			case ".json":
				if json.Valid(data) {
					n.views = append(n.views, "json")
				}
			case ".zip", ".tar", ".tgz", ".gz":
				if index, err := archiveIndex(data); err == nil {
					n.contents = index
					n.views = append(n.views, "archive")
				}
			}
		}
		if !text && len(n.views) == 0 {
			n.views = []string{"info", "text", "hex"}
		} else {
			n.views = append(n.views, "text", "hex", "info")
		}
	}
	n.choose(n.views[0])
}

func (v *Viewer) choose(view string) {
	if view == "hex" && v.view != "hex" {
		v.previous = v.view
	}
	v.view = view
	v.offset, v.left = 0, 0
	v.lines = nil
	switch view {
	case "text":
		s := strings.ToValidUTF8(string(v.data), "�")
		s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\t", "    ")
		v.lines = strings.SplitN(strings.TrimSuffix(s, "\n"), "\n", 200001)
	case "json":
		var pretty bytes.Buffer
		if indentFits(v.data) && json.Indent(&pretty, v.data, "", "  ") == nil {
			v.lines = strings.SplitN(strings.TrimRight(pretty.String(), "\r\n"), "\n", 200001)
		} else {
			v.lines = strings.SplitN(string(v.data), "\n", 200001)
		}
	case "table":
		v.lines = tableLines(v.data, v.file.MIME == "text/tab-separated-values")
	case "archive", "folder":
		v.lines = v.info()
		if v.contents != nil {
			v.lines = append(v.lines, fmt.Sprintf("Entries  %d", len(v.contents.entries)))
		}
	case "info":
		v.lines = v.info()
	}
	if len(v.lines) > 200000 {
		v.lines = v.lines[:200000]
		v.truncated = true
	}
}

func (v *Viewer) info() []string {
	a := []string{v.file.Name, "Path  " + shortPath(v.file.Path), "Type  " + v.file.MIME, "Mode  " + v.file.Mode, "Modified  " + v.file.Modified}
	if v.file.Size != nil {
		a = append(a, fmt.Sprintf("Size  %d bytes", *v.file.Size))
	}
	if v.preview != nil {
		bounds := v.preview.Bounds()
		a = append(a, fmt.Sprintf("Image  %d × %d", bounds.Dx(), bounds.Dy()))
	}
	return a
}

func (v *Viewer) Enabled(m string) bool {
	switch m {
	case "clear_filter":
		return v.Filter != ""
	case "toggle_header":
		return v.view == "table"
	case "toggle_hex":
		return slices.Contains(v.views, "hex")
	case "toggle_line_numbers", "toggle_wrap":
		return v.view == "text" || v.view == "json"
	case "select_previous", "select_next", "select_first", "select_last", "toggle_navigator", "filter":
		return v.hasList()
	case "go_parent":
		return v.parent != nil
	case "open_entry":
		return v.contents != nil
	case "reload", "toggle_inspector", "next_view", "previous_view", "show_view",
		"scroll_to_top", "scroll_to_bottom", "scroll_up", "scroll_down", "page_down", "page_up", "half_page_down", "half_page_up", "scroll_left", "scroll_right":
		return len(v.views) > 0
	}
	return true
}

func (v *Viewer) Method(m string, a Args) (any, Effect, *proto.Error) {
	result := map[string]any{}
	var fx Effect
	var e *proto.Error
	if m == "open_entry" && v.contents != nil && v.parent != nil {
		return nil, fx, proto.Errorf("refused", "open the container separately to browse it")
	}
	if !v.Enabled(m) {
		return nil, fx, inactive(m)
	}
	switch m {
	case "open":
		if a.Index < 0 || a.Index >= len(a.Items) {
			e = proto.Errorf("bad_request", "index %d is outside items", a.Index)
			break
		}
		if err := v.Load(a.Items, a.Index); err != nil {
			e = FileErr(err)
		}
	case "close":
		fx.Close = true
	case "reload":
		e = v.reload()
	case "select_first", "select_last", "select_next", "select_previous":
		e = v.selectMatch(m)
	case "toggle_navigator":
		v.Navigator = !v.Navigator
	case "toggle_header":
		v.Header = !v.Header
	case "toggle_wrap":
		v.Wrap = !v.Wrap
		v.left = 0
	case "toggle_line_numbers":
		v.Numbers = !v.Numbers
	case "toggle_inspector":
		v.Inspector = !v.Inspector
	case "toggle_hex":
		if !v.Enabled(m) {
			e = inactive(m)
			break
		}
		if v.view == "hex" {
			next := v.previous
			if next == "" {
				next = v.views[0]
			}
			v.choose(next)
		} else {
			v.choose("hex")
		}
	case "show_view":
		if !slices.Contains([]string{"image", "table", "json", "archive", "folder", "text", "hex", "info"}, a.View) {
			e = proto.Errorf("bad_request", "unknown view %q", a.View)
			break
		}
		if !slices.Contains(v.views, a.View) {
			e = proto.Errorf("conflict", "the %s view cannot show this item", a.View)
			break
		}
		v.choose(a.View)
	case "next_view", "previous_view":
		if len(v.views) == 0 {
			e = inactive(m)
			break
		}
		delta := 1
		if m == "previous_view" {
			delta = -1
		}
		v.choose(v.views[(slices.Index(v.views, v.view)+delta+len(v.views))%len(v.views)])
	case "filter", "clear_filter":
		if m == "filter" && a.Text == nil {
			fx.Prompt = m
			fx.Initial = v.Filter
			break
		}
		if a.Text != nil && m == "filter" {
			v.setFilter(*a.Text)
			v.Navigator = true
		} else {
			v.setFilter("")
		}
	case "go_parent":
		e = v.back()
	case "open_entry":
		e = v.openEntry()
	case "scroll_to_top", "scroll_to_bottom", "scroll_up", "scroll_down", "page_down", "page_up", "half_page_down", "half_page_up", "scroll_left", "scroll_right":
		step := max(1, v.height)
		switch m {
		case "scroll_to_top":
			v.offset = 0
		case "scroll_to_bottom":
			v.offset = maxFileBytes
		case "scroll_up":
			v.offset--
		case "scroll_down":
			v.offset++
		case "page_up":
			v.offset -= step
		case "page_down":
			v.offset += step
		case "half_page_up":
			v.offset -= max(1, step/2)
		case "half_page_down":
			v.offset += max(1, step/2)
		case "scroll_left":
			v.left = max(0, v.left-max(1, v.width/2))
		case "scroll_right":
			v.left = min(maxFileBytes, v.left+max(1, v.width/2))
		}
	default:
		e = proto.Errorf("method_not_found", "method not found: %q", m)
	}
	return result, fx, e
}

func (v *Viewer) Draw(w, h int) []string {
	v.height, v.width = max(1, h-2), w
	page := v.height
	infoWidth, navWidth := 0, 0
	var info []string
	if v.Inspector && w >= 48 {
		infoWidth = min(36, w/3)
		info = v.info()
	}
	navWidth = v.navWidth()
	items, current := v.list()
	navStart := v.navStart()
	cols := max(1, w-infoWidth-navWidth)
	tag := v.view
	if v.truncated {
		tag += " · truncated"
	}
	title := v.file.Name
	if v.parent != nil {
		title = v.parent.file.Name + " · " + title
	}
	if i, found := slices.BinarySearch(v.matches, current); found {
		title += fmt.Sprintf(" · %d of %d", i+1, len(v.matches))
	}
	if v.Filter != "" {
		title += " · /" + v.Filter
	}
	body := []string{}
	switch v.view {
	case "image":
		body = renderImage(v.preview, cols, page)
	case "hex":
		n := (len(v.data) + 15) / 16
		v.offset = max(0, min(v.offset, n-page))
		tag += fmt.Sprintf("  %d bytes", len(v.data))
		for i := v.offset; i < min(n, v.offset+page); i++ {
			p := v.data[i*16 : min(i*16+16, len(v.data))]
			line := strings.TrimSuffix(hex.Dump(p), "\n")
			body = append(body, fmt.Sprintf("%08x", i*16)+line[8:])
		}
	default:
		lines := v.lines
		showNumbers := v.Numbers && (v.view == "text" || v.view == "json")
		if v.view == "table" && v.Header && len(lines) > 0 {
			body = append(body, "\x1b[1m    "+clean(lines[0])+"\x1b[0m")
			lines = lines[1:]
			page = max(1, page-1)
		}
		v.offset = max(0, min(v.offset, len(lines)-page))
		tag += fmt.Sprintf("  %d-%d/%d", min(v.offset+1, len(lines)), min(v.offset+page, len(lines)), len(lines))
		for i := v.offset; i < len(lines) && len(body) < v.height; i++ {
			line := lines[i]
			if len(line) > 65536 {
				line = line[:65536] + "…"
			}
			line = clean(line)
			if v.view == "json" {
				line = colorJSON(ansi.Truncate(line, min(65536, max(cols+v.left, cols*v.height)), ""))
			}
			if showNumbers || v.view == "table" {
				line = fmt.Sprintf("\x1b[2m%3d \x1b[0m%s", i+1, line)
			}
			if v.Wrap && cols > 2 && ansi.StringWidth(line) > cols {
				for _, part := range strings.Split(ansi.Hardwrap(line, cols, true), "\n") {
					body = append(body, part)
					if len(body) >= v.height {
						break
					}
				}
			} else {
				body = append(body, line)
			}
		}
	}
	rows := []string{Header(title, tag, w)}
	for i := 0; i < v.height; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		if v.left > 0 {
			line = ansi.Cut(line, v.left, v.left+cols)
		}
		if infoWidth > 0 {
			txt := ""
			if i < len(info) {
				txt = info[i]
			}
			line = FitStyled(line, cols)
			line += strings.Repeat(" ", max(0, cols-ansi.StringWidth(line))) + "│" + Fit(txt, infoWidth-1)
		}
		if navWidth > 0 {
			txt := ""
			j := navStart + i
			if j < len(v.matches) {
				idx := v.matches[j]
				mark := "  "
				if idx == current {
					mark = "❯ "
				}
				txt = mark + itemLabel(items[idx])
			} else if i == 0 && v.Filter != "" {
				txt = "no matches"
			}
			line = Header(txt, "", navWidth-1) + "│" + line
		}
		rows = append(rows, line)
	}
	return rows
}

func tableLines(data []byte, tsv bool) []string {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	if tsv {
		r.Comma = '\t'
	}
	var rows [][]string
	widths := [128]int{}
	count := 0
	for len(rows) < 100000 && count < 300000 {
		fields, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return []string{err.Error()}
		}
		fields = fields[:min(len(fields), len(widths))]
		for j, s := range fields {
			fields[j] = Fit(s, 60)
			widths[j] = max(widths[j], ansi.StringWidth(fields[j]))
		}
		rows = append(rows, fields)
		count += len(fields)
	}
	var out []string
	total := 0
	for _, row := range rows {
		for i, s := range row {
			row[i] = s + strings.Repeat(" ", widths[i]-ansi.StringWidth(s))
		}
		line := strings.Join(row, " │ ")
		out = append(out, line)
		total += len(line)
		if total > maxFileBytes {
			break
		}
	}
	return out
}

func ValidateItems(items []Item, index int) *proto.Error {
	if len(items) > 4096 {
		return proto.Errorf("bad_request", "at most 4096 items are supported")
	}
	if index < 0 || index >= len(items) {
		return proto.Errorf("bad_request", "index %d is outside items", index)
	}
	for i, item := range items {
		if item.Kind != "file" && item.Kind != "directory" {
			return proto.Errorf("bad_request", "item %d: invalid kind %q", i, item.Kind)
		}
		if !filepath.IsAbs(item.Path) {
			return proto.Errorf("bad_request", "item %d: the path %q is not absolute", i, item.Path)
		}
	}
	return nil
}

// Bound whitespace expansion before asking encoding/json to allocate it.
// For a deeply nested input display its original text.
func indentFits(data []byte) bool {
	depth, extra := 0, 0
	quoted, escape := false, false
	for _, b := range data {
		if escape {
			escape = false
			continue
		}
		if quoted {
			switch b {
			case '\\':
				escape = true
			case '"':
				quoted = false
			}
			continue
		}
		switch b {
		case '"':
			quoted = true
		case '{', '[':
			depth++
			extra += depth*2 + 1
		case '}', ']':
			depth--
			extra += depth*2 + 1
		case ',':
			extra += depth*2 + 1
		case ':':
			extra++
		}
		if extra > maxFileBytes || depth < 0 {
			return false
		}
	}
	return true
}
