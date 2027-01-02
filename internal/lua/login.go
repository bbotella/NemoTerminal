// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// Only an explicit call starts a login shell. Read the marked line
// instead of treating a shell's greeting as search path components.
func (r *runtime) loginPath(L *lua.LState) int {
	if r.extra.inDraw {
		L.RaiseError("cannot ask the login shell while drawing")
	}
	shell := os.Getenv("SHELL")
	if !filepath.IsAbs(shell) {
		shell = "/bin/sh"
	}
	cmd := `printf '\n__nemo_path__%s\n' "$PATH"`
	switch filepath.Base(shell) {
	case "fish":
		cmd = `printf '\n__nemo_path__%s\n' (string join : $PATH)`
	case "nu", "nushell":
		cmd = `print ("__nemo_path__" + ($env.PATH | str join ':'))`
	}
	parent := r.context()
	if r.kind == kindScript && r.script.ctx != nil {
		parent = r.script.ctx
	}
	if r.loading && L.Context() != nil {
		parent = L.Context()
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	var path string
	var err error
	r.unlocked(func() {
		p, e := startProc([]string{shell, "-l", "-c", cmd}, execOptions{discard: [2]bool{false, true}}, nil)
		if e != nil {
			err = e
			return
		}
		waitProcess(ctx, p, 0)
		if ctx.Err() != nil {
			err = ctx.Err()
			return
		}
		if p.waitErr != nil {
			err = p.waitErr
			return
		}
		for _, line := range strings.Split(p.out.String(), "\n") {
			if v, ok := strings.CutPrefix(line, "__nemo_path__"); ok {
				path = v
			}
		}
		if path == "" {
			err = fmt.Errorf("login shell returned no path")
		}
	})
	return pushResult(L, lua.LString(path), err)
}
