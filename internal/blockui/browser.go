// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type Browser struct {
	lastVisible                       string
	Loading, Loaded                   bool
	Dir                               string
	Hidden                            bool
	Filter                            string
	entries                           []Item
	visible                           []int
	index, top, width, height, hidden int
}

// Folder is an immutable navigation request. A read builds a replacement
// off screen. Failure or cancellation leaves the old listing usable.
type Folder struct {
	Dir, Selected, Filter string
	Hidden                bool
}

func (r Folder) Read(ctx context.Context) (*Browser, error) {
	items, err := listContext(ctx, r.Dir)
	if err != nil {
		return nil, err
	}
	b := &Browser{Dir: r.Dir, Hidden: r.Hidden, Filter: r.Filter, entries: items, Loaded: true}
	b.applyFilter(r.Selected)
	return b, ctx.Err()
}

func (b *Browser) applyFilter(selectPath string) {
	// Keep the last real selection while no row matches the filter.
	if selectPath != "" {
		b.lastVisible = selectPath
	} else {
		selectPath = b.lastVisible
	}
	b.hidden, b.index, b.top = 0, 0, 0
	b.visible = b.visible[:0]
	filter := strings.ToLower(b.Filter)
	for i, e := range b.entries {
		if !b.Hidden && strings.HasPrefix(e.Name, ".") {
			b.hidden++
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(e.Name), filter) {
			continue
		}
		if e.Path == selectPath {
			b.index = len(b.visible)
		}
		b.visible = append(b.visible, i)
	}
}

func (b *Browser) Selection() Item {
	if b.index < 0 || b.index >= len(b.visible) {
		return Item{}
	}
	return b.entries[b.visible[b.index]]
}

func (b *Browser) current(a Args) Item {
	if a.Path != "" {
		path := Expand(a.Path, b.Dir)
		for _, v := range b.entries {
			if v.Path == path {
				return v
			}
		}
		return Item{Path: path, Name: filepath.Base(path)}
	}
	if a.At != nil {
		i := b.top + a.At.Y - 1
		if i < 0 || i >= len(b.visible) || a.At.Y < 1 || a.At.Y > b.height {
			return Item{}
		}
		return b.entries[b.visible[i]]
	}
	return b.Selection()
}

func (b *Browser) Enabled(method string) bool {
	switch method {
	case "cancel_read":
		return b.Loading
	case "clear_filter":
		return b.Filter != "" && !b.Loading
	case "filter":
		return b.Loaded && !b.Loading
	case "go_parent":
		return b.Dir != "/"
	}
	return true
}

func inactive(method string) *proto.Error {
	return proto.Errorf("conflict", "action %q does not apply now", method)
}

func (b *Browser) Method(m string, a Args) (any, Effect, *proto.Error) {
	result := map[string]any{}
	var fx Effect
	item := b.current(a)
	path := item.Path
	change := func(dir, selectPath string) {
		fx.Folder = &Folder{Dir: dir, Selected: selectPath, Hidden: b.Hidden}
	}
	if b.Loading {
		switch m {
		case "filter", "clear_filter", "rename", "open_entry", "enter_folder", "toggle_hidden":
			return nil, fx, inactive(m)
		}
	}
	var perr *proto.Error
	switch m {
	case "selected", "drag", "menu":
		if m == "menu" {
			rows := []any{}
			if path != "" {
				args := map[string]string{"path": path}
				for _, k := range [][2]string{{"open_entry", "Open"}, {"rename", "Rename"}, {"", ""}, {"copy_path", "Copy Path"}} {
					if k[0] == "" {
						rows = append(rows, map[string]bool{"separator": true})
						continue
					}
					rows = append(rows, map[string]any{"action": k[0], "args": args, "title": k[1]})
				}
			}
			result["items"] = rows
			if a.At == nil {
				result["anchor"] = map[string]int{"x": 0, "y": b.index - b.top + 1, "width": b.width, "height": 1}
			}
		} else if path != "" {
			if m == "selected" {
				item = selected(item)
			} else if v, e := Inspect(path); e == nil {
				item = v
			}
			if m == "drag" {
				if a.At != nil {
					fx.Drag = []Item{item}
				}
			} else {
				result["items"] = []Item{item}
			}
		}
	case "cancel_read":
		if !b.Loading {
			perr = inactive(m)
		} else {
			fx.CancelRead = true
		}
	case "filter":
		if !b.Loaded {
			perr = inactive(m)
			break
		}
		if a.Text == nil {
			fx.Prompt = "filter"
			fx.Initial = b.Filter
		} else {
			b.Filter = *a.Text
			b.applyFilter(path)
		}
	case "clear_filter":
		if b.Filter == "" {
			perr = inactive(m)
		} else {
			b.Filter = ""
			b.applyFilter(path)
		}
	case "toggle_hidden":
		b.Hidden = !b.Hidden
		b.applyFilter(path)
	case "select_first":
		b.index = 0
	case "select_last":
		b.index = len(b.visible) - 1
	case "select_next":
		b.index++
	case "select_previous":
		b.index--
	case "page_up":
		b.index -= max(1, b.height)
	case "page_down":
		b.index += max(1, b.height)
	case "go_parent":
		change(filepath.Dir(b.Dir), b.Dir)
	case "go_home":
		change(Home(), "")
	case "reload":
		change(b.Dir, path)
		fx.Folder.Filter = b.Filter
	case "go_to", "enter_folder", "open_entry":
		if m == "go_to" && a.Path == "" {
			fx.Prompt = "go_to"
			fx.Initial = shortPath(b.Dir)
			break
		}
		if path == "" {
			perr = inactive(m)
			break
		}
		if m == "go_to" || m == "enter_folder" && a.Path != "" {
			change(path, "")
			break
		}
		if item.Kind == "directory" || item.Kind == "link" && item.MIME == "inode/directory" {
			change(path, "")
			break
		}
		if m == "enter_folder" {
			perr = inactive(m)
			break
		}
		if item.Kind == "other" || item.Kind == "link" && item.Modified == "" {
			fx.Copy = path
			break
		}
		for _, i := range b.visible {
			e := b.entries[i]
			if e.Kind == "link" && e.MIME != "inode/directory" && e.Modified != "" {
				e.Kind = "file"
			}
			if e.Kind != "file" {
				continue
			}
			if e.Path == path {
				fx.Index = len(fx.Open)
			}
			fx.Open = append(fx.Open, e)
		}
		if len(fx.Open) == 0 || fx.Open[fx.Index].Path != path {
			item.Kind = "file"
			fx.Open = []Item{item}
			fx.Index = 0
		}
	case "rename":
		if path == "" {
			perr = inactive(m)
			break
		}
		if a.Name == nil {
			fx.Prompt = "rename"
			fx.Initial = item.Name
			fx.Path = path
			break
		}
		name := *a.Name
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, "\x00/") {
			perr = proto.Errorf("bad_request", "expected a file name, not a path")
			break
		}
		dst := filepath.Join(filepath.Dir(path), name)
		if dst == path {
			break
		}
		if _, err := os.Lstat(dst); err == nil {
			perr = proto.Errorf("conflict", "%s already exists", name)
			break
		} else if !os.IsNotExist(err) {
			perr = FileErr(err)
			break
		}
		if err := renameExclusive(path, dst); err != nil {
			perr = FileErr(err)
			break
		}
		change(b.Dir, dst)
	case "copy_folder_path":
		fx.Copy = b.Dir
	case "copy_path":
		if path == "" {
			perr = inactive(m)
		} else {
			fx.Copy = path
		}
	case "close":
		fx.Close = true
	default:
		return nil, fx, proto.Errorf("method_not_found", "method not found: %q", m)
	}
	b.index = max(0, min(b.index, len(b.visible)-1))
	return result, fx, perr
}

func (b *Browser) Draw(w, h int) []string {
	b.width = w
	b.height = max(1, h-2)
	b.top = max(0, min(b.index, max(b.top, b.index-b.height+1)))
	right := fmt.Sprintf("%d/%d", min(b.index+1, len(b.visible)), len(b.visible))
	if b.Filter != "" {
		right += " · /" + b.Filter
	}
	if b.hidden > 0 {
		right += fmt.Sprintf(" · %d hidden", b.hidden)
	}
	lines := []string{Header(shortPath(b.Dir), right, w)}
	for j := b.top; j < min(len(b.visible), b.top+b.height); j++ {
		item := b.entries[b.visible[j]]
		cursor := "  "
		if j == b.index {
			cursor = "❯ "
		}
		label := item.Name
		if item.Kind == "directory" {
			label += "/"
		}
		size := "-"
		if item.Size != nil {
			size = fmt.Sprint(*item.Size)
		}
		t, _ := time.Parse(time.RFC3339Nano, item.Modified)
		meta := ""
		if w >= 55 {
			meta = fmt.Sprintf("%8s  %s  %s", size, t.Format("Jan _2 15:04"), item.Mode)
		} else if w > 24 {
			meta = size
		}
		lines = append(lines, Header(cursor+label, meta, w))
	}
	if len(b.visible) == 0 {
		lines = append(lines, "  No matching files")
	}
	return lines
}

// DropDirectory resolves a mouse drop at the time it is offered. A later
// navigation cannot change the destination of an in-progress upload.
func (b *Browser) DropDirectory(at *Point) string {
	if at != nil {
		row := b.current(Args{At: at})
		if row.Kind == "directory" || row.Kind == "link" && row.MIME == "inode/directory" {
			return row.Path
		}
	}
	return b.Dir
}

// PointAt selects a row in the viewport, ignoring the header and footer.
func (b *Browser) PointAt(at Point) string {
	item := b.current(Args{At: &at})
	if item.Path != "" {
		b.index = b.top + at.Y - 1
	}
	return item.Path
}
