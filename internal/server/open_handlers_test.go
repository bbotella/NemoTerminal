// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
)

// covers: TREE-HANDLER-001
func TestHandlerOptions(t *testing.T) {
	s := &Server{}
	handlers := map[string]*programCreator{}
	for name, mimes := range map[string]string{
		"org.example.generic":   `[{"types":["text/*"]}]`,
		"org.example.canonical": `[{"types":["text/csv"],"many":true}]`,
		"org.example.editor":    `[{"types":["image/*"]}]`,
	} {
		handlers[name] = &programCreator{flavors: map[string]blockFlavor{name: {Flavor: name, Open: json.RawMessage(mimes)}}, methods: map[string]any{"open": true}}
	}
	s.programs.index.Store(&programIndex{flavors: handlers})
	cfg := nlua.LoadConfigSource("init.lua", `rex.set("open.handlers.text/csv","org.example.editor")`, nlua.LoadOptions{})
	defer cfg.Close()
	list := s.openers(cfg, "text/csv", "")
	if len(list) != 4 || list[0].flavor != "org.example.editor" || list[1].flavor != "org.example.canonical" || list[2].flavor != "org.example.generic" || list[3].flavor != ViewerFlavor {
		t.Fatal(list)
	}
	items := []blockui.Item{{Path: "/x"}, {Path: "/y"}}
	for n, choice := range list {
		got, i := choice.selectItems(items, 1)
		if n%2 == 0 && (len(got) != 1 || i != 0 || got[0].Path != "/y") || n%2 == 1 && (len(got) != 2 || i != 1) {
			t.Fatalf("choice %d %#v %d", n, got, i)
		}
	}
	if len(s.openers(cfg, "text/csv", "org.example.missing")) != 0 {
		t.Fatal("unavailable handler")
	}
}
