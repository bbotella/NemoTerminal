// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const module = "github.com/bbotella/NemoTerminal"

// allowed are the packages of this module the terminal UI may depend on,
// each with what lies below it.
var allowed = []string{"pkg", "internal/tui", "internal/vt", "third_party/cvt", "internal/keymatch", "internal/keyenc", "internal/sockbuf"}

// TestArchBoundary lists what the UI's packages import from this module,
// with and without the ghostty tag, and fails on anything not allowed.
//
// covers: ARCH-BOUNDARY-002
func TestArchBoundary(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	for _, tags := range []string{"", "ghostty"} {
		out, err := exec.Command(goBin, "list", "-tags", tags, "-deps", "-f", "{{.ImportPath}}", module+"/internal/tui/...").Output()
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				t.Fatalf("go list (tags %q): %v\n%s", tags, err, ee.Stderr)
			}
			t.Fatalf("go list (tags %q): %v", tags, err)
		}
		self := false
		for _, d := range strings.Fields(string(out)) {
			if d == module+"/internal/tui" {
				self = true
			}
			if !strings.HasPrefix(d, module+"/") || isAllowed(strings.TrimPrefix(d, module+"/")) {
				continue
			}
			t.Errorf("the terminal UI depends on %s (tags %q); ARCH-BOUNDARY-002 allows only %v", d, tags, allowed)
		}
		if !self {
			t.Errorf("go list -deps did not list internal/tui itself (tags %q); output:\n%s", tags, out)
		}
	}
}

func isAllowed(p string) bool {
	for _, a := range allowed {
		if p == a || strings.HasPrefix(p, a+"/") {
			return true
		}
	}
	return false
}

// TestIsAllowed checks the prefix rule the boundary test relies on.
//
// covers: ARCH-BOUNDARY-002
func TestIsAllowed(t *testing.T) {
	for p, want := range map[string]bool{
		"pkg/clientcore": true, "internal/tui/draw": true, "internal/vt": true,
		"internal/server": false, "internal/cli": false, "internal/vtx": false, "internal/lua": false,
	} {
		if got := isAllowed(p); got != want {
			t.Errorf("isAllowed(%q) = %v, want %v", p, got, want)
		}
	}
}
