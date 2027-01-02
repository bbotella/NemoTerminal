// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package skillguide

import (
	_ "embed"
	"slices"
	"strings"
)

//go:embed areas.md
var sections string

var Areas = []string{"run", "blocks", "clients", "hosts", "forward", "files", "api", "events"}

func Area(name string) string {
	i := slices.Index(Areas, name)
	if i < 0 {
		return ""
	}
	parts := strings.Split(strings.TrimSpace(sections), "\n# ")
	return "# " + strings.TrimPrefix(parts[i], "# ") + "\n"
}

func Full() string { return Guide(false) + "\n" + sections }
