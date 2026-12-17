// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestStrip(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"top-level prose",
			`{"type":"object","title":"T","description":"D","examples":[1],"example":2,"$comment":"C"}`,
			`{"type":"object"}`},
		{"nested in items",
			`{"type":"array","items":{"type":"string","description":"D","enum":["a"]}}`,
			`{"type":"array","items":{"type":"string","enum":["a"]}}`},
		{"nested in anyOf",
			`{"anyOf":[{"type":"string","title":"T"},{"type":"null","description":"D"}]}`,
			`{"anyOf":[{"type":"string"},{"type":"null"}]}`},
		{"properties named like prose keys survive",
			`{"type":"object","properties":{"title":{"type":"string","description":"D"},"description":{"type":"string"},"examples":{"type":"array"}},"required":["title","description"]}`,
			`{"type":"object","properties":{"title":{"type":"string"},"description":{"type":"string"},"examples":{"type":"array"}},"required":["title","description"]}`},
		{"other name maps",
			`{"$defs":{"title":{"type":"string","title":"x"}},"definitions":{"description":{"type":"integer"}},"patternProperties":{"^x":{"description":"D","type":"string"}},"dependentSchemas":{"examples":{"required":["a"],"$comment":"c"}}}`,
			`{"$defs":{"title":{"type":"string"}},"definitions":{"description":{"type":"integer"}},"patternProperties":{"^x":{"type":"string"}},"dependentSchemas":{"examples":{"required":["a"]}}}`},
		{"deep nesting",
			`{"properties":{"a":{"properties":{"b":{"oneOf":[{"items":{"description":"D","const":1}}]}}}}}`,
			`{"properties":{"a":{"properties":{"b":{"oneOf":[{"items":{"const":1}}]}}}}}`},
		{"scalars and limits kept",
			`{"type":"integer","minimum":0,"maximum":10,"default":3,"additionalProperties":false}`,
			`{"type":"integer","minimum":0,"maximum":10,"default":3,"additionalProperties":false}`},
		{"non-object name map value is stripped as a value",
			`{"properties":[{"title":"x","type":"string"}]}`,
			`{"properties":[{"type":"string"}]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var in, want any
			if err := json.Unmarshal([]byte(c.in), &in); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(c.want), &want); err != nil {
				t.Fatal(err)
			}
			if got := strip(in); !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				t.Fatalf("got %s\nwant %s", g, c.want)
			}
		})
	}
}

func TestCheckVersion(t *testing.T) {
	const pinned = "rex 1.0.1"
	ok := func(s string) func() (string, error) { return func() (string, error) { return s, nil } }
	cases := []struct {
		name    string
		version func() (string, error)
		wantErr bool
	}{
		{"match", ok("rex 1.0.1\ncommit: fd6318a2\n"), false},
		{"match with spaces", ok("  rex 1.0.1  \n"), false},
		{"other version", ok("rex 1.0.2\n"), true},
		{"empty", ok(""), true},
		{"command failed", func() (string, error) { return "", errors.New("not found") }, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := checkVersion(pinned, c.version); (err != nil) != c.wantErr {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestFirstLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "VERSION")
	if err := os.WriteFile(p, []byte("rex 1.0.1\ncommit: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := firstLine(p); err != nil || got != "rex 1.0.1" {
		t.Fatalf("got %q %v", got, err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := firstLine(empty); err == nil {
		t.Fatal("empty file accepted")
	}
	// The committed pin is readable and names a rex version.
	if got, err := firstLine(filepath.Join("..", "..", "testdata", "rex", "VERSION")); err != nil || got == "" {
		t.Fatalf("pinned VERSION: %q %v", got, err)
	}
}
