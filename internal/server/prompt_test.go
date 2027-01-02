// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: TREE-UI-001
func TestActionPrompts(t *testing.T) {
	ts, _ := startConfigServer(t, `rex.action{name="ask",title="Ask",run=function()
 local text,why=rex.ui.input{title="Hello",value="Test",timeout=3}
 if not text then return why end
 local ids=rex.ui.pick{title="Choices",items={"a","b"},multiple=true,timeout=3}
 return {text=text,ids=ids}
 end}`)
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	app := func() *clientcore.Conn {
		c, e := clientcore.Dial(ctx, ts.ep, proto.ClientInfo{Kind: "app", Name: "Demo"})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	a, b := app(), app()
	type request struct {
		ID     string `json:"call_id"`
		Action string
		Prompt struct {
			Title, Value string
			Multiple     bool
			Items        []struct{ ID string }
		}
	}
	event := func(c *clientcore.Conn, name string) request {
		t.Helper()
		for {
			select {
			case ev, ok := <-c.Events():
				if !ok {
					t.Fatal("client closed")
				}
				var v struct {
					Type    string
					Payload request
				}
				if json.Unmarshal(ev.Payload, &v) == nil && v.Type == name {
					return v.Payload
				}
			case <-ctx.Done():
				t.Fatal("waiting for", name)
			}
		}
	}
	answer := func(c *clientcore.Conn, id string, res obj) error {
		return c.Call(ctx, "client.reply", o("call_id", id, "result", res), nil)
	}
	result := make(chan string, 1)
	ask := func() {
		raw, err := a.CallRaw(ctx, "client.action", o("action", "ask"))
		if err != nil {
			result <- err.Error()
		} else {
			result <- string(raw)
		}
	}
	go ask()
	one, two := event(a, "client_prompt_requested"), event(b, "client_prompt_requested")
	if one.Prompt.Value != "Test" || one.Action != "ask" {
		t.Fatal(one)
	}
	if e := answer(b, two.ID, o("text", " yes ")); e != nil {
		t.Fatal(e)
	}
	if done := event(a, "client_prompt_ended"); done.ID != one.ID {
		t.Fatal(done)
	}
	choice := event(a, "client_prompt_requested")
	if !choice.Prompt.Multiple || len(choice.Prompt.Items) != 2 {
		t.Fatal(choice)
	}
	if e := answer(a, choice.ID, o("ids", []string{"invalid"})); e == nil {
		t.Fatal("unknown item accepted")
	}
	if e := answer(a, choice.ID, o("ids", []string{"a", "b"})); e != nil {
		t.Fatal(e)
	}
	if got := <-result; !strings.Contains(got, `"text":" yes "`) || !strings.Contains(got, `"ids":["a","b"]`) {
		t.Fatal(got)
	}
	go ask()
	next := event(a, "client_prompt_requested")
	if e := answer(a, next.ID, o("cancelled", true)); e != nil {
		t.Fatal(e)
	}
	if got := <-result; !strings.Contains(got, "cancelled") {
		t.Fatal(got)
	}
}
