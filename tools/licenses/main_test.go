// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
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
	ok := component{Name: "y", Files: []licenseFile{{Name: "LICENSE", Kinds: []string{"MIT"}}, {Name: "NOTICE"}}}
	if err := check([]component{ok}); err != nil {
		t.Errorf("an MIT component with a NOTICE failed: %v", err)
	}
}
