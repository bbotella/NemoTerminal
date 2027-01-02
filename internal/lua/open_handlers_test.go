// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import "testing"

// covers: TREE-HANDLER-001
func TestOpenHandlerSettings(t *testing.T) {
	c := LoadConfigSource("init.lua", `
 rex.set("open.handlers",{["text/*"]="org.example.text",["*/*"]="org.demo.default"})
 rex.set("open.handlers.text/plain","org.example.plain")
 rex.set("open.handlers.bad","org.demo.invalid")
 rex.set("open.handlers.text/csv","x")
 rex.set("open.handlers.image/gif",false)
 `, LoadOptions{})
	defer c.Close()
	if c.Failed || len(c.Diagnostics) != 2 {
		t.Fatalf("handler settings: %v", c.Diagnostics)
	}
	if c.OpenHandler("text/plain") != "org.example.plain" || c.OpenHandler("text/csv") != "org.example.text" || c.OpenHandler("image/png") != "org.demo.default" {
		t.Fatal(c.Settings)
	}
}
