// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Items and Index always name the outer file on the host. A child
// borrows the containing file's index and can return to it without
// touching the disk or resolving an archive entry as a local path.
func (v *Viewer) Load(items []Item, index int) error {
	if index < 0 || index >= len(items) {
		return fmt.Errorf("item index %d out of range", index)
	}
	n := Viewer{Items: items, Index: index, Inspector: v.Inspector, Wrap: v.Wrap}
	if err := n.loadPath(items[index].Path); err != nil {
		return err
	}
	n.Navigator = n.hasList()
	n.setFilter("")
	*v = n
	return nil
}

func (v *Viewer) loadPath(name string) error {
	item, err := Inspect(name)
	if err != nil {
		return err
	}
	if item.Kind == "directory" {
		entries, e := list(name)
		if e != nil {
			return e
		}
		slices.SortStableFunc(entries, func(a, b Item) int { return strings.Compare(a.Name, b.Name) })
		for i := range entries {
			if entries[i].Kind == "directory" {
				entries[i].Name += "/"
			}
		}
		v.contents = &collection{entries: entries}
		v.prepare(item, nil, false)
		return nil
	}
	data, more, err := Read(name, maxFileBytes)
	if err != nil {
		return err
	}
	v.prepare(item, data, more)
	return nil
}

func (v *Viewer) hasList() bool {
	return v.parent != nil || len(v.Items) > 1 || v.contents != nil
}

func (v *Viewer) list() ([]Item, int) {
	if v.parent != nil {
		return v.parent.contents.entries, v.child
	}
	if len(v.Items) > 1 {
		return v.Items, v.Index
	}
	if v.contents != nil {
		return v.contents.entries, -1
	}
	return nil, -1
}

func itemLabel(it Item) string {
	if it.Name != "" {
		return it.Name
	}
	return filepath.Base(it.Path)
}

func (v *Viewer) setFilter(q string) {
	v.Filter = q
	v.matches = nil
	list, _ := v.list()
	lower := strings.ToLower(q)
	for i, it := range list {
		if lower == "" || strings.Contains(strings.ToLower(itemLabel(it)), lower) {
			v.matches = append(v.matches, i)
		}
	}
}

func (v *Viewer) enter(i int) *proto.Error {
	var parent *Viewer
	switch {
	case v.parent != nil:
		parent = v.parent
	case v.contents != nil:
		p := *v
		parent = &p
	default:
		return inactive("open_entry")
	}
	if i < 0 || i >= len(parent.contents.entries) {
		return inactive("open_entry")
	}
	item := parent.contents.entries[i]
	n := Viewer{Items: parent.Items, Index: parent.Index, parent: parent, child: i, Inspector: v.Inspector, Wrap: v.Wrap, Navigator: v.Navigator}
	if parent.contents.member != nil {
		if item.Kind != "file" {
			return proto.Errorf("refused", "this archive entry is not a regular file")
		}
		data, more, err := parent.contents.member(i)
		if err != nil {
			return FileErr(err)
		}
		n.prepare(item, data, more)
	} else if err := n.loadPath(item.Path); err != nil {
		return FileErr(err)
	}
	n.file.Name = itemLabel(item)
	parent.lastChild = i + 1
	if v.parent == nil && len(v.Items) > 1 {
		n.Navigator = true
		n.setFilter("")
	} else {
		n.Filter, n.matches = v.Filter, v.matches
	}
	*v = n
	return nil
}

func (v *Viewer) back() *proto.Error {
	if v.parent == nil {
		return inactive("go_parent")
	}
	p := v.parent
	if len(p.Items) == 1 {
		p.Navigator, p.Filter, p.matches = v.Navigator, v.Filter, v.matches
	}
	p.Inspector = v.Inspector
	*v = *p
	return nil
}

func (v *Viewer) openEntry() *proto.Error {
	if v.contents == nil {
		return inactive("open_entry")
	}
	if v.parent != nil {
		return proto.Errorf("refused", "open the container separately to browse it")
	}
	i := v.lastChild - 1
	if len(v.Items) > 1 {
		if i < 0 {
			i = 0
		}
	} else if !slices.Contains(v.matches, i) {
		if len(v.matches) == 0 {
			return inactive("open_entry")
		}
		i = v.matches[0]
	}
	return v.enter(i)
}

func (v *Viewer) selectIndex(i int) *proto.Error {
	if v.parent != nil || len(v.Items) == 1 {
		return v.enter(i)
	}
	n := Viewer{Items: v.Items, Index: i, Inspector: v.Inspector, Wrap: v.Wrap, Navigator: v.Navigator, Filter: v.Filter, matches: v.matches}
	if err := n.loadPath(v.Items[i].Path); err != nil {
		return FileErr(err)
	}
	*v = n
	return nil
}

func (v *Viewer) selectMatch(m string) *proto.Error {
	_, current := v.list()
	i, active := slices.BinarySearch(v.matches, current)
	switch m {
	case "select_first":
		i = 0
	case "select_last":
		i = len(v.matches) - 1
	case "select_next":
		if active {
			i++
		}
	case "select_previous":
		i--
	}
	if i < 0 || i >= len(v.matches) {
		return inactive(m)
	}
	if v.matches[i] == current {
		return nil
	}
	return v.selectIndex(v.matches[i])
}

func (v *Viewer) navStart() int {
	_, current := v.list()
	index, _ := slices.BinarySearch(v.matches, current)
	return max(0, min(index-v.height/2, len(v.matches)-v.height))
}

func (v *Viewer) navWidth() int {
	if v.Navigator && v.hasList() && v.width >= 56 {
		return min(26, v.width/4)
	}
	return 0
}

func (v *Viewer) PointAt(at Point) string {
	if at.X < 0 || at.X >= v.navWidth() || at.Y < 1 || at.Y > v.height {
		return ""
	}
	i := v.navStart() + at.Y - 1
	if i < len(v.matches) {
		_ = v.selectIndex(v.matches[i])
	}
	return ""
}

func (v *Viewer) reload() *proto.Error {
	var n Viewer
	n.Inspector, n.Wrap = v.Inspector, v.Wrap
	if err := n.Load(v.Items, v.Index); err != nil {
		return FileErr(err)
	}
	if p := v.parent; p != nil {
		if n.contents == nil {
			return inactive("reload")
		}
		n.setFilter(p.Filter)
		n.Navigator = p.Navigator
		pos := slices.IndexFunc(n.contents.entries, func(it Item) bool { return itemLabel(it) == v.file.Name })
		if pos < 0 {
			return proto.Errorf("not_found", "entry no longer in the collection")
		}
		if e := n.enter(pos); e != nil {
			return e
		}
	}
	n.Navigator = n.hasList() && v.Navigator
	if n.hasList() {
		n.setFilter(v.Filter)
	}
	if slices.Contains(n.views, v.view) {
		n.choose(v.view)
		n.offset = v.offset
	}
	n.Header, n.Numbers = v.Header, v.Numbers
	*v = n
	return nil
}
