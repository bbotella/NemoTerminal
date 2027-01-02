// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"strings"
	"testing"
)

// keysOf returns the keys of a JSON object in the order they appear.
func keysOf(t *testing.T, raw []byte) []string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not an object: %s", raw)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

// covers: TREE-M-BLOCKS-002, TREE-M-BLOCKS-001
func TestTerminalAPIMethods(t *testing.T) {
	raw, err := json.Marshal(terminalAPI())
	if err != nil {
		t.Fatal(err)
	}
	var api struct {
		Methods map[string]json.RawMessage `json:"methods"`
	}
	if err := json.Unmarshal(raw, &api); err != nil {
		t.Fatal(err)
	}
	if len(api.Methods) != 22 {
		t.Errorf("%d methods, want 22", len(api.Methods))
	}
	for name, m := range api.Methods {
		want := "description,input_schema,output_schema"
		if name == "clear" || name == "reset" {
			want += ",actions"
		}
		if got := strings.Join(keysOf(t, m), ","); got != want {
			t.Errorf("%s: keys %s, want %s", name, got, want)
		}
		var e struct {
			Description string         `json:"description"`
			Input       map[string]any `json:"input_schema"`
		}
		_ = json.Unmarshal(m, &e)
		if e.Description == "" || e.Input["type"] != "object" {
			t.Errorf("%s: description %q, input_schema %v", name, e.Description, e.Input)
		}
	}
	var write struct {
		Input struct {
			Required []string `json:"required"`
		} `json:"input_schema"`
	}
	_ = json.Unmarshal(api.Methods["write"], &write)
	if strings.Join(write.Input.Required, ",") != "data" {
		t.Errorf("write input_schema requires %v, want data", write.Input.Required)
	}
	for name, title := range map[string]string{"clear": "Clear Terminal", "reset": "Reset Terminal"} {
		var e struct {
			Actions []json.RawMessage `json:"actions"`
		}
		_ = json.Unmarshal(api.Methods[name], &e)
		if len(e.Actions) != 1 {
			t.Fatalf("%s: %d actions", name, len(e.Actions))
		}
		if got := strings.Join(keysOf(t, e.Actions[0]), ","); got != "name,title,description,category,keywords" {
			t.Errorf("%s action keys: %s", name, got)
		}
		var a map[string]string
		_ = json.Unmarshal(e.Actions[0], &a)
		if a["name"] != name || a["title"] != title || a["category"] != "Pane" || a["description"] == "" || a["keywords"] == "" {
			t.Errorf("%s action: %v", name, a)
		}
	}
}

// covers: SRV-API-002
func TestBlockTypesHelpSchemas(t *testing.T) {
	raw, _ := json.Marshal(blockTypesHelp())
	var bts []struct {
		Creator string                       `json:"creator"`
		Flavors []string                     `json:"flavors"`
		Methods []map[string]json.RawMessage `json:"methods"`
	}
	if err := json.Unmarshal(raw, &bts); err != nil || len(bts) != 6 {
		t.Fatalf("block types: %v %s", err, raw)
	}
	var all []map[string]json.RawMessage
	for _, bt := range bts {
		if len(bt.Flavors) == 0 || len(bt.Methods) == 0 {
			t.Errorf("%s: flavors %v, %d methods", bt.Creator, bt.Flavors, len(bt.Methods))
		}
		all = append(all, bt.Methods...)
	}
	for _, m := range all {
		if m["args_schema"] == nil || m["output_schema"] == nil || m["invoke"] == nil {
			t.Errorf("method %s lacks a schema or invoke", m["name"])
		}
		name := strings.Trim(string(m["name"]), `"`)
		if (name == "clear" || name == "reset" || name == "select_next" || name == "toggle_hex") && m["actions"] == nil || name == "write" && m["actions"] != nil {
			t.Errorf("method %s: actions %s", name, m["actions"])
		}
	}
}
