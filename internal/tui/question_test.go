// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// covers: TUI-PROMPT-001
func TestQuestionReply(t *testing.T) {
	const init = `rex.action{name="ask",title="Ask",run=function()
 local text,why=rex.ui.input{title="Build name",value="old",timeout=8}
 if not text then return why end
 local choices,why=rex.ui.pick{title="Choose parts",items={"red","green","blue"},multiple=true,timeout=8}
 if not choices then return why end
 local thing=rex.ui.pick{title="Choose target",items={"old"},allow_other=true,timeout=8}
 return {text=text,ids=choices,other=thing}
 end}`
	h := startUIWith(t, Options{initLua: init}, "/bin/cat")
	h.waitText("work")
	ask := func() <-chan string {
		result := make(chan string, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var v struct{ Result json.RawMessage }
			err := h.c.Call(ctx, "client.action", map[string]string{"action": "ask"}, &v)
			if err != nil {
				result <- err.Error()
			} else {
				result <- string(v.Result)
			}
		}()
		return result
	}
	a := ask()
	h.waitText("Build name")
	h.send("test42\r")
	h.waitText("Choose parts")
	h.send("\t\t\r")
	h.waitText("Choose target")
	h.send("elsewhere\r")
	var answer struct {
		Text  string
		IDs   []string
		Other struct{ Text string }
	}
	raw := <-a
	if json.Unmarshal([]byte(raw), &answer) != nil || answer.Text != "test42" || strings.Join(answer.IDs, ",") != "red,green" || answer.Other.Text != "elsewhere" {
		t.Fatalf("reply %s", raw)
	}
	a = ask()
	h.waitText("Build name")
	h.send("\x03")
	if raw := <-a; raw != `"cancelled"` {
		t.Fatalf("cancel returned %s", raw)
	}
	h.waitFor("dismissed", func(v string) bool { return !strings.Contains(v, "Build name") })
	h.send("typing-again")
	h.waitText("typing-again")
}

// covers: TUI-PROMPT-001
func TestQuestionClosedByPeer(t *testing.T) {
	const init = `rex.action{name="ask",title="Ask",run=function()return rex.ui.input{title="Who goes first",timeout=8} end}`
	h := startUIWith(t, Options{initLua: init}, "/bin/cat")
	h.waitText("work")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- h.c.Call(ctx, "client.action", map[string]string{"action": "ask"}, nil) }()
	var callID string
	for callID == "" {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case ev, ok := <-h.c.Events():
			if !ok {
				t.Fatal("closed")
			}
			var msg struct {
				Type    string
				Payload struct {
					ID string `json:"call_id"`
				}
			}
			if json.Unmarshal(ev.Payload, &msg) == nil && msg.Type == "client_prompt_requested" {
				callID = msg.Payload.ID
			}
		}
	}
	h.waitText("Who goes first")
	h.call("client.reply", map[string]any{"call_id": callID, "result": map[string]string{"text": "peer"}}, nil)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	h.waitFor("dismissed", func(v string) bool { return !strings.Contains(v, "Who goes first") })
	h.send("typing-again")
	h.waitText("typing-again")
}
