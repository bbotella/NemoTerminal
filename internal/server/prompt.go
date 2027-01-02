// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type actionCaller struct {
	inprocCaller
	action string
}

type question struct {
	Kind        string       `json:"kind"`
	Title       string       `json:"title"`
	Value       string       `json:"value,omitempty"`
	Confirm     string       `json:"confirm,omitempty"`
	Placeholder string       `json:"placeholder,omitempty"`
	Multiple    bool         `json:"multiple,omitempty"`
	AllowOther  bool         `json:"allow_other,omitempty"`
	Items       []promptItem `json:"items,omitempty"`
}

type promptResponse struct {
	v              any
	reason, detail string
}

type clientQuestion struct {
	session, block, action string
	config                 question
	answers                chan promptResponse
	onOpen                 func()
}

func (c actionCaller) Prompt(ctx context.Context, p map[string]any, timeout time.Duration) (any, string, string) {
	var opt question
	if err := json.Unmarshal(rawJSON(p), &opt); err != nil {
		return nil, "failed", err.Error()
	}
	q := &clientQuestion{action: c.action, config: opt}
	result := q.ask(ctx, c.s, nil, timeout)
	return result.v, result.reason, result.detail
}

func (opt question) validate() error {
	if opt.Title == "" {
		return fmt.Errorf("prompt title is required")
	}
	if opt.Kind == "input" {
		if len(opt.Items) != 0 || opt.Multiple || opt.AllowOther {
			return fmt.Errorf("unexpected list options on an input prompt")
		}
		return nil
	}
	if opt.Kind != "pick" {
		return fmt.Errorf("expected input or pick")
	}
	if len(opt.Items) == 0 || len(opt.Items) > 2000 || opt.Multiple && opt.AllowOther {
		return fmt.Errorf("invalid prompt list")
	}
	seen := map[string]bool{}
	for _, it := range opt.Items {
		if it.ID == "" || seen[it.ID] || it.Title == "" {
			return fmt.Errorf("invalid prompt item")
		}
		seen[it.ID] = true
	}
	return nil
}

// The action has one call ID per client. The target map is local to
// this request. A reply is accepted only from a listed connection.
func (q *clientQuestion) ask(ctx context.Context, s *Server, only *conn, timeout time.Duration) promptResponse {
	if err := q.config.validate(); err != nil {
		return promptResponse{reason: "failed", detail: err.Error()}
	}
	if len(rawJSON(q.config)) > 512<<10 {
		return promptResponse{reason: "failed", detail: "prompt is too large"}
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	timeout = min(timeout, time.Hour)
	clients := map[*conn]string{}
	reason := "no_client"
	s.mu.Lock()
	for c := range s.conns {
		if q.block != "" && c != only {
			continue
		}
		if c.info.Kind != "app" {
			if c == only {
				reason = "unsupported"
			}
			continue
		}
		if c.revision < 17 {
			reason = "unsupported"
			continue
		}
		if q.block != "" {
			sess, err := s.session(q.session)
			if err != nil || !sess.clients[c] {
				continue
			}
		}
		if len(c.prompts) >= 64 {
			reason = "busy"
			continue
		}
		clients[c] = ""
	}
	q.answers = make(chan promptResponse, len(clients))
	for c := range clients {
		c.callSeq++
		id := strconv.Itoa(c.callSeq)
		clients[c] = id
		if c.prompts == nil {
			c.prompts = map[string]*clientQuestion{}
		}
		c.prompts[id] = q
		ev := o("call_id", id)
		if q.action != "" {
			ev = append(ev, kv{"action", q.action})
		}
		if q.block != "" {
			ev = append(ev, kv{"session_id", q.session}, kv{"block_id", q.block})
		}
		ev = append(ev, kv{"prompt", q.config}, kv{"timeout_ms", timeout.Milliseconds()})
		c.sendEvent(o("type", "client_prompt_requested", "payload", ev))
	}
	s.mu.Unlock()
	if len(clients) > 0 && q.onOpen != nil {
		q.onOpen()
	}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for c, id := range clients {
			if c.prompts[id] == q {
				delete(c.prompts, id)
				c.sendEvent(o("type", "client_prompt_ended", "payload", o("call_id", id)))
			}
		}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	result := promptResponse{reason: reason}
	for range len(clients) {
		select {
		case v := <-q.answers:
			switch v.reason {
			case "", "cancelled":
				return v
			case "busy", "failed":
				result = v
			case "unsupported":
				if result.reason == "no_client" {
					result = v
				}
			}
		case <-timer.C:
			return promptResponse{reason: "timeout"}
		case <-ctx.Done():
			return promptResponse{reason: "cancelled"}
		case <-s.stopped:
			return promptResponse{reason: "cancelled"}
		}
	}
	return result
}

func (q *clientQuestion) parse(req ClientReplyInput) (promptResponse, error) {
	if req.Error != nil {
		switch req.Error.Code {
		case "not_supported":
			return promptResponse{reason: "unsupported"}, nil
		case "conflict":
			return promptResponse{reason: "busy"}, nil
		default:
			return promptResponse{reason: "failed", detail: req.Error.Message}, nil
		}
	}
	var r struct {
		Text      *string  `json:"text"`
		IDs       []string `json:"ids"`
		Cancelled bool     `json:"cancelled"`
	}
	if json.Unmarshal(req.Result, &r) != nil {
		return promptResponse{}, fmt.Errorf("expected a prompt result")
	}
	if r.Cancelled && r.Text == nil && r.IDs == nil {
		return promptResponse{reason: "cancelled"}, nil
	}
	if r.Text != nil && r.IDs == nil && !r.Cancelled {
		if q.config.Kind == "input" {
			return promptResponse{v: *r.Text}, nil
		}
		if q.config.AllowOther {
			return promptResponse{v: map[string]any{"text": *r.Text}}, nil
		}
	}
	if r.IDs != nil && r.Text == nil && !r.Cancelled && q.config.Kind == "pick" {
		valid := map[string]bool{}
		for _, item := range q.config.Items {
			valid[item.ID] = true
		}
		for _, id := range r.IDs {
			if !valid[id] {
				return promptResponse{}, fmt.Errorf("unknown or repeated item %q", id)
			}
			delete(valid, id)
		}
		if q.config.Multiple {
			return promptResponse{v: r.IDs}, nil
		}
		if len(r.IDs) == 1 {
			return promptResponse{v: r.IDs[0]}, nil
		}
	}
	return promptResponse{}, fmt.Errorf("result does not match the question")
}

func (c *conn) cancelQuestions(sid string) {
	for id, q := range c.prompts {
		if sid != "" && q.session != sid {
			continue
		}
		delete(c.prompts, id)
		q.answers <- promptResponse{reason: "no_client"}
	}
}

// The public client connection is never itself a block. Internal
// blocks use a scoped prompt callback tied to their invoking client.
func blockPromptOnly(name string) handler {
	return func(*Server, *conn, json.RawMessage) (any, *proto.Error) {
		return nil, proto.Errorf("bad_request", "only a block can call %s, through its own session", name)
	}
}
