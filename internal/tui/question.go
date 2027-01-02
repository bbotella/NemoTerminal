// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"github.com/bbotella/NemoTerminal/internal/tui/finder"
	"github.com/bbotella/NemoTerminal/internal/tui/input"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// A call ID belongs to one app connection. Other apps can receive the
// same question and answer first. Do not retain it across a connection
// change or close a newer prompt in response to a late notification.
type serverQuestion struct {
	ID        string `json:"call_id"`
	Session   string `json:"session_id"`
	TimeoutMS int64  `json:"timeout_ms"`
	Prompt    struct {
		Kind, Title, Value, Confirm, Placeholder string
		Multiple                                 bool
		AllowOther                               bool `json:"allow_other"`
		Items                                    []struct {
			ID, Title, Subtitle, Detail string
			Selected                    bool
		}
	} `json:"prompt"`
	conn  *clientcore.Conn
	timer *time.Timer
	edit  *prompt
	list  *openFinder
}

// Keep control characters out of captions and form defaults.
func questionText(v string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, v)
}

func (u *UI) requestQuestion(raw []byte) {
	var ev struct {
		Payload serverQuestion `json:"payload"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Payload.ID == "" || u.st.Conn == nil {
		return
	}
	q := &ev.Payload
	q.conn = u.st.Conn
	if u.question != nil || !u.keysFree() || q.Session != "" && q.Session != u.o.SessionID {
		q.reply(u.o.Timeout, nil, "conflict")
		return
	}
	opt := &q.Prompt
	title := questionText(opt.Title)
	switch opt.Kind {
	case "input":
		p := u.newPrompt(title, questionText(opt.Value))
		p.placeholder = questionText(opt.Placeholder)
		p.confirm = questionText(opt.Confirm)
		p.onLoop = func(s string) { u.answerQuestion(q, map[string]any{"text": s}) }
		p.cancel = func() { u.cancelQuestion(q) }
		q.edit = p
		u.prompt = p
		u.syncMatching()
	case "pick":
		if len(opt.Items) == 0 {
			q.reply(u.o.Timeout, nil, "not_supported")
			return
		}
		entries := make([]finder.Item, len(opt.Items))
		selected := 0
		for i, it := range opt.Items {
			entries[i] = finder.Item{Title: questionText(it.Title), Detail: questionText(strings.TrimSpace(it.Subtitle + " " + it.Detail)), Value: i}
			if it.Selected {
				if opt.Multiple {
					entries[i].Hint = "✓"
				} else {
					selected = i
				}
			}
		}
		f := finder.New(title, entries, nil)
		f.Move(selected)
		if opt.Value != "" {
			f.SetQuery(questionText(opt.Value))
		}
		u.showFinder(f, nil)
		q.list = u.finder
		u.finder.cancel = func() { u.cancelQuestion(q) }
	default:
		q.reply(u.o.Timeout, nil, "not_supported")
		return
	}
	u.question = q
	if q.TimeoutMS > 0 {
		wait := time.Duration(min(q.TimeoutMS, int64(time.Hour/time.Millisecond))) * time.Millisecond
		q.timer = time.AfterFunc(wait, func() { u.post(func() { u.endQuestion(q) }) })
	}
	u.dirty()
	u.release(true)
}

func (q *serverQuestion) reply(timeout time.Duration, result any, code string) {
	data := map[string]any{"call_id": q.ID}
	if code != "" {
		data["error"] = map[string]string{"code": code, "message": "prompt unavailable"}
	} else {
		data["result"] = result
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_ = q.conn.Call(ctx, "client.reply", data, nil)
	}()
}

func (u *UI) endQuestion(q *serverQuestion) {
	if q == nil || u.question != q {
		return
	}
	if q.timer != nil {
		q.timer.Stop()
	}
	u.question = nil
	if q.list != nil && u.finder == q.list {
		u.finder = nil
	}
	if q.edit != nil && u.prompt == q.edit {
		u.prompt = nil
	}
	u.syncMatching()
	u.dirty()
}

func (u *UI) answerQuestion(q *serverQuestion, result any) {
	if q != u.question {
		return
	}
	u.endQuestion(q)
	if u.st.Conn == q.conn {
		q.reply(u.o.Timeout, result, "")
	}
}

func (u *UI) cancelQuestion(q *serverQuestion) {
	u.answerQuestion(q, map[string]any{"cancelled": true})
}

// Special keys for multiple choice. The usual finder handles filtering,
// navigation, paste, scrolling and cancellation.
func (u *UI) questionKey(e input.Event) bool {
	q := u.question
	if q == nil || q.list == nil || q.list != u.finder || e.Kind != input.Key && e.Kind != input.Perform {
		return false
	}
	k := e.Key
	if k.Action == "release" {
		return false
	}
	if k.Key != "enter" && !(k.Key == "tab" && k.Mods == "" && q.Prompt.Multiple) {
		return false
	}
	if k.Action == "repeat" {
		return true
	}
	f := q.list.f
	it, ok := f.Selected()
	opt := &q.Prompt
	if k.Key == "tab" {
		if ok {
			idx := it.Value.(int)
			item := &opt.Items[idx]
			item.Selected = !item.Selected
			hint := ""
			if item.Selected {
				hint = "✓"
			}
			f.SetHint(idx, hint)
			f.Move(1)
		}
		return true
	}
	if !ok && opt.AllowOther && f.Query() != "" {
		u.answerQuestion(q, map[string]any{"text": f.Query()})
		return true
	}
	ids := []string{}
	if opt.Multiple {
		for _, item := range opt.Items {
			if item.Selected {
				ids = append(ids, item.ID)
			}
		}
	} else if ok {
		ids = append(ids, opt.Items[it.Value.(int)].ID)
	} else {
		return true
	}
	u.answerQuestion(q, map[string]any{"ids": ids})
	return true
}
