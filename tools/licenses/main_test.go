// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	for text, want := range map[string][]string{
		"Permission is hereby granted, free of charge, to any person":                                     {"MIT"},
		"Apache License\n Version 2.0, January 2004":                                                      {"Apache-2.0"},
		"Redistribution and use in source and binary forms ... Neither the name of Google":                {"BSD-3-Clause"},
		"Redistribution and use in source and binary forms, with or without modification":                 {"BSD-2-Clause"},
		"Permission to use, copy, modify, and/or distribute this software for any purpose":                {"ISC"},
		"UNICODE LICENSE V3\nPermission is hereby granted, free of charge":                                {"MIT", "Unicode-3.0"},
		"This program is free software; you can redistribute it under the terms of the GNU GPL version 3": nil,
		"GNU GENERAL PUBLIC LICENSE Version 3":                                                            {"GPL"},
		"GNU LESSER GENERAL PUBLIC LICENSE Version 3 ... the GNU General Public License":                  {"LGPL"},
		"Mozilla Public License Version 2.0":                                                              {"MPL"},
	} {
		if got := classify(text); !slices.Equal(got, want) {
			t.Errorf("classify(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestCheckRefuses(t *testing.T) {
	gpl := component{Name: "x", Files: []licenseFile{{Name: "COPYING", Kinds: nil}}}
	if check([]component{gpl}) == nil {
		t.Error("a component with no recognised licence passed")
	}
	mixed := component{Name: "z", Files: []licenseFile{{Name: "LICENSE", Kinds: []string{"MIT"}}, {Name: "COPYING.LGPL", Kinds: []string{"LGPL"}}}}
	if check([]component{mixed}) == nil {
		t.Error("an MIT component with an LGPL file passed")
	}
	unknown := component{Name: "u", Files: []licenseFile{{Name: "LICENSE", Kinds: []string{"MIT"}}, {Name: "LICENSE-OTHER"}}}
	if check([]component{unknown}) == nil {
		t.Error("a component with an unrecognised licence file passed")
	}
	ok := component{Name: "y", Files: []licenseFile{{Name: "LICENSE", Kinds: []string{"MIT"}}, {Name: "NOTICE"}, {Name: "PATENTS"}}}
	if err := check([]component{ok}); err != nil {
		t.Errorf("an MIT component with a NOTICE failed: %v", err)
	}
}

// A static Linux build names musl and Zig's runtime, read from the pinned
// Zig, with their licence text.
func TestLibcMusl(t *testing.T) {
	cache := t.TempDir()
	zig := filepath.Join(cache, "zig-x86_64-linux-0.17.1")
	mit := "Permission is hereby granted, free of charge, to any person"
	for p, text := range map[string]string{"LICENSE": "Zig " + mit, "lib/libc/musl/COPYRIGHT": "musl " + mit} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(zig, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(zig, p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	comps, err := libcComponents(cache, "musl")
	if err != nil {
		t.Fatal(err)
	}
	for i := range comps {
		if comps[i].Files, err = licenseFiles(comps[i].Dir, comps[i].Only); err != nil {
			t.Fatal(err)
		}
	}
	if len(comps) != 2 || !strings.HasPrefix(comps[0].Name, "musl") || !strings.HasPrefix(comps[0].Files[0].Text, "musl ") || check(comps) != nil {
		t.Errorf("musl components = %+v", comps)
	}
	if none, err := libcComponents(cache, ""); err != nil || none != nil {
		t.Errorf("no libc: %v, %v", none, err)
	}
	if _, err := libcComponents(t.TempDir(), "musl"); err == nil {
		t.Error("musl without a Zig passed")
	}
}
