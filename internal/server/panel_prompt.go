// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/internal/blockui"
)

type panelQuestion struct {
	done    chan panelAnswer
	items   []promptItem
	index   int
	multi   bool
	other   bool
	filter  string
	matches []int
	title   string
}

type panelAnswer struct {
	v      any
	reason string
}

type promptItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Subtitle string `json:"subtitle,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

func (m *luaPanel) prompt(ctx context.Context, opt map[string]any) (any, string) {
	p := m.p
	q := &panelQuestion{done: make(chan panelAnswer, 1)}
	q.title, _ = opt["title"].(string)
	q.multi, _ = opt["multiple"].(bool)
	q.other, _ = opt["allow_other"].(bool)
	initial, _ := opt["value"].(string)
	if opt["kind"] == "pick" {
		items, _ := opt["items"].([]any)
		if len(items) == 0 || len(items) > 2000 {
			return nil, "failed"
		}
		for _, v := range items {
			var it promptItem
			switch x := v.(type) {
			case string:
				it.ID = x
				it.Title = x
			case map[string]any:
				it.ID, _ = x["id"].(string)
				it.Title, _ = x["title"].(string)
				it.Selected, _ = x["selected"].(bool)
				it.Subtitle, _ = x["subtitle"].(string)
				it.Detail, _ = x["detail"].(string)
				it.Icon, _ = x["icon"].(string)
			}
			if it.ID == "" || it.Title == "" {
				return nil, "failed"
			}
			if it.Selected && !q.multi {
				q.index = len(q.items)
			}
			q.items = append(q.items, it)
			q.matches = append(q.matches, len(q.items)-1)
		}
		q.search(initial)
	}
	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		return nil, "cancelled"
	}
	if p.prompt != nil {
		p.mu.Unlock()
		return nil, "busy"
	}
	// Release the invoking connection only once it can answer the
	// question. A paste may contain the shortcut and its first answer.
	release := func() {
		if m.release != nil {
			close(m.release)
			m.release = nil
		}
	}
	if m.actionSession == nil || m.actionSession != m.session.Load() {
		p.mu.Unlock()
		return nil, "cancelled"
	}
	client, session, action := m.caller, *m.actionSession, m.action
	if client != nil {
		p.mu.Unlock()
		kind, _ := opt["kind"].(string)

		placeholder, _ := opt["placeholder"].(string)
		confirm, _ := opt["confirm"].(string)
		ask := &clientQuestion{
			session: session,
			block:   p.t.block.ID,
			action:  action,
			config: question{
				Title: q.title, Value: initial, Kind: kind, Items: q.items,
				Multiple: q.multi, AllowOther: q.other, Confirm: confirm, Placeholder: placeholder,
			},
		}
		ask.onOpen = func() {
			p.mu.Lock()
			release()
			p.mu.Unlock()
		}
		result := ask.ask(ctx, p.t.srv, client, time.Hour)
		if result.reason != "no_client" && result.reason != "unsupported" && result.reason != "busy" {
			return result.v, result.reason
		}
		p.mu.Lock()
	}
	if p.closed.Load() || ctx.Err() != nil || m.actionSession != m.session.Load() {
		p.mu.Unlock()
		return nil, "cancelled"
	}
	p.question = q
	p.prompt = &blockui.Effect{Initial: initial, Prompt: q.title}
	p.cursor = utf8.RuneCountInString(initial)
	p.drawLocked()
	release()
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.question == q {
			p.question = nil
			p.prompt = nil
			p.drawLocked()
		}
	}()
	select {
	case <-p.t.procDone:
		return nil, "cancelled"
	case a := <-q.done:
		return a.v, a.reason
	case <-ctx.Done():
		return nil, "timeout"
	}
}

// Filter the picker while retaining selections that move off screen.
func (q *panelQuestion) search(text string) {
	if text == q.filter {
		return
	}
	q.filter = text
	q.matches = q.matches[:0]
	q.index = 0
	needle := strings.ToLower(text)
	for i, item := range q.items {
		if strings.Contains(strings.ToLower(item.Title+" "+item.Subtitle+" "+item.Detail), needle) {
			q.matches = append(q.matches, i)
		}
	}
}

func (q *panelQuestion) count() int {
	n := len(q.matches)
	if q.other && q.filter != "" {
		n++
	}
	return n
}

func (q *panelQuestion) rows(width, height int) []string {
	if height < 1 {
		return nil
	}
	title := fmt.Sprintf("%d of %d", len(q.matches), len(q.items))
	if q.multi {
		chosen := 0
		for _, item := range q.items {
			if item.Selected {
				chosen++
			}
		}
		title += fmt.Sprintf(" · %d selected   tab select · enter done", chosen)
	} else {
		title += "   enter choose"
	}
	var rows []string
	if height > 1 {
		rows = append(rows, blockui.Fit("── "+title+" · esc cancel", width))
		height--
	}
	if q.count() == 0 {
		return append(rows, " No matches")
	}
	start := max(0, min(q.index-height/2, q.count()-height))
	for i := start; i < min(start+height, q.count()); i++ {
		prefix := "  "
		if i == q.index {
			prefix = "❯ "
		}
		var label string
		if i == len(q.matches) {
			label = fmt.Sprintf("Use %q", q.filter)
		} else {
			item := q.items[q.matches[i]]
			if q.multi {
				if item.Selected {
					prefix += "[x] "
				} else {
					prefix += "[ ] "
				}
			}
			label = item.Title
			if item.Subtitle != "" {
				label += "  " + item.Subtitle
			}
			if item.Detail != "" {
				label += "   " + item.Detail
			}
		}
		rows = append(rows, blockui.Fit(prefix+label, width))
	}
	return rows
}

func (q *panelQuestion) stroke(key, value string) bool {
	var a panelAnswer
	q.search(value)
	switch key {
	case "esc":
		a.reason = "cancelled"
	case "enter":
		switch {
		case len(q.items) == 0:
			a.v = value
		case q.multi:
			ids := []string{}
			for _, it := range q.items {
				if it.Selected {
					ids = append(ids, it.ID)
				}
			}
			a.v = ids
		case q.index < len(q.matches):
			a.v = q.items[q.matches[q.index]].ID
		case q.other && value != "":
			a.v = map[string]any{"text": value}
		default:
			return true
		}
	default:
		if len(q.items) == 0 {
			return false
		}
		switch key {
		case "up", "ctrl+p":
			q.index = max(0, q.index-1)
		case "down", "ctrl+n":
			q.index = max(0, min(q.count()-1, q.index+1))
		case "pgup":
			q.index = max(0, q.index-10)
		case "pgdown":
			q.index = max(0, min(q.count()-1, q.index+10))
		case "tab":
			if q.multi && q.index < len(q.matches) {
				it := &q.items[q.matches[q.index]]
				it.Selected = !it.Selected
			}
		default:
			return false
		}
		return true
	}
	select {
	case q.done <- a:
	default:
	}
	return true
}
