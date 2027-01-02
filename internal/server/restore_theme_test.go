// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
	"time"
)

// covers: TERM-THEME-001
func TestRestoreTerminalTheme(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := shortDir(t)
	first, stop := runResumeServer(t, dir)
	c := dial(t, first)
	s, b := oneBlock(t, c, "light", "/bin/sh", "-c", "exec sleep 60")
	c.bm(s, b, "set_theme", map[string]any{
		"background": "#fbfbfb",
		"foreground": "#101010",
		"palette":    []string{"1=ab2030"},
		"scheme":     "light",
	}, nil)
	stop()
	next, _ := runResumeServer(t, dir)
	c = dial(t, next)
	c.attach(s)
	var out struct{ Content string }
	waitFor(t, 3*time.Second, "restored theme", func() bool {
		c.bm(s, b, "format", map[string]any{"format": "vt", "extra_palette": true}, &out)
		return strings.Contains(out.Content, "\x1b]4;1;rgb:ab/20/30")
	})
}
