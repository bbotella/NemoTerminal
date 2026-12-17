// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const module = "github.com/bbotella/NemoTerminal"

// TestArchBoundary walks the import graph of the client packages and fails
// if it reaches a server-side package.
//
// covers: ARCH-BOUNDARY-001
func TestArchBoundary(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	forbidden := []string{"internal/server", "internal/vt", "internal/persist", "internal/lua"}
	for _, pkg := range []string{module + "/pkg/proto", module + "/pkg/clientcore"} {
		out, err := exec.Command(goBin, "list", "-deps", "-f", "{{.ImportPath}}", pkg).Output()
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				t.Fatalf("go list %s: %v\n%s", pkg, err, ee.Stderr)
			}
			t.Fatalf("go list %s: %v", pkg, err)
		}
		deps := strings.Fields(string(out))
		self := false
		for _, d := range deps {
			if d == pkg {
				self = true
			}
			for _, f := range forbidden {
				p := module + "/" + f
				if d == p || strings.HasPrefix(d, p+"/") {
					t.Errorf("%s depends on %s (ARCH-BOUNDARY-001)", pkg, d)
				}
			}
		}
		if !self {
			t.Errorf("go list -deps %s did not list the package itself; output:\n%s", pkg, out)
		}
	}
}
