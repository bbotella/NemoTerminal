// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: PLUG-CATALOG-001
func TestCreatorBudget(t *testing.T) {
	entry := func(name string, size int) any {
		return o("name", name, "api", o("example", strings.Repeat("x", size)))
	}
	builtin := []any{entry("native", 120)}
	plugins := []any{entry("b", 400000), entry("a", 400000), entry("c", 280000), map[string]any{"name": "d"}}
	out := fitCreators(builtin, plugins)
	body, err := json.Marshal(o("creators", out))
	if err != nil || len(body) >= proto.MaxMessageBytes || len(out) != 4 || strings.Contains(string(body), `"name":"a"`) {
		t.Fatalf("entries=%d,size=%d,error=%v", len(out), len(body), err)
	}
	for i, name := range []string{"b", "c", "d", "native"} {
		if creatorName(out[i]) != name {
			t.Errorf("item %d=%q", i, creatorName(out[i]))
		}
	}
	if len(plugins) != 4 || creatorName(plugins[0]) != "b" {
		t.Fatal("modified shared list")
	}
}
