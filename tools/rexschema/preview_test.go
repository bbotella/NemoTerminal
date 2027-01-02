// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

// covers: PROTO-PREVIEW-001
func TestPreviewActions(t *testing.T) {
	m := method(map[string]any{"name": "select_next", "actions": []any{map[string]any{
		"name": "select_next", "title": "omit", "repeats": true, "no_palette": true}}})
	a := m["actions"].([]any)[0].(map[string]any)
	if len(a) != 3 || a["repeats"] != true || a["no_palette"] != true || a["title"] != nil {
		t.Fatalf("action: %#v", a)
	}
}
