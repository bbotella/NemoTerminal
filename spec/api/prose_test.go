// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package apispec

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
)

// proseKeys and nameMaps mirror tools/rexschema's strip rule: a prose keyword
// may only appear as a name inside a map whose keys are names.
var (
	proseKeys = map[string]bool{
		"description": true, "title": true, "examples": true, "example": true,
		"$comment": true,
	}
	nameMaps = map[string]bool{
		"properties": true, "patternProperties": true, "$defs": true,
		"definitions": true, "dependentSchemas": true,
	}
)

// TestNoProse keeps the clean room (constitution §4): the committed schemas
// hold interface facts only, never the reference's descriptive prose.
func TestNoProse(t *testing.T) {
	n := 0
	err := fs.WalkDir(FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}
		b, err := FS.ReadFile(path)
		if err != nil {
			return err
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Errorf("%s: %v", path, err)
			return nil
		}
		n++
		for _, p := range findProse(v, path) {
			t.Errorf("prose keyword at %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 100 {
		t.Fatalf("walked only %d JSON files", n)
	}
}

func findProse(v any, at string) []string {
	var out []string
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if proseKeys[k] {
				out = append(out, at+"/"+k)
				continue
			}
			if names, ok := x.(map[string]any); ok && nameMaps[k] {
				for name, sub := range names {
					out = append(out, findProse(sub, at+"/"+k+"/"+name)...)
				}
				continue
			}
			out = append(out, findProse(x, at+"/"+k)...)
		}
	case []any:
		for _, x := range t {
			out = append(out, findProse(x, at+"[]")...)
		}
	}
	return out
}

func TestFindProse(t *testing.T) {
	var v any
	_ = json.Unmarshal([]byte(`{"properties":{"title":{"type":"string"}},"items":[{"description":"x"}]}`), &v)
	got := findProse(v, "x")
	if len(got) != 1 || got[0] != "x/items[]/description" {
		t.Fatalf("got %v", got)
	}
}
