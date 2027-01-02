// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"path/filepath"
	"testing"
)

// covers: WIN-SHELL-001, FS-UP-001, FS-DOWN-001
func TestWindowsCopyPaths(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\Nemo`)
	f := fsBlock{dir: `D:\Elsewhere`}
	for from, want := range map[string]string{
		"/C:/Docs/añadir":  `C:\Docs\añadir`,
		"/D:/":             `D:\`,
		"E:/Lab":           `E:\Lab`,
		`\test\a`:          `C:\test\a`,
		"/top/common":      `C:\top\common`,
		`~\file`:           `C:\Users\Nemo\file`,
		"relative/dir":     `D:\Elsewhere\relative\dir`,
		`\\share\dir\some`: `\\share\dir\some`,
	} {
		if got := f.resolve(from); got != want || !filepath.IsAbs(got) {
			t.Errorf("path %q resolved to %q, want %q", from, got, want)
		}
	}
}
