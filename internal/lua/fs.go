// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	lua "github.com/yuin/gopher-lua"
)

type fileCall struct {
	op, path, second          string
	exclusive, follow, append bool
}

func (r *runtime) fsTable() *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("home_dir", L.NewFunction(func(L *lua.LState) int { home, err := os.UserHomeDir(); return pushResult(L, lua.LString(home), err) }))
	t.RawSetString("script_dir", L.NewFunction(func(L *lua.LState) int {
		if r.dir == "" {
			L.Push(lua.LNil)
		} else {
			p, _ := filepath.Abs(r.dir)
			L.Push(lua.LString(p))
		}
		return 1
	}))
	for _, op := range []string{"exists", "read", "write", "list", "mkdir", "realpath", "remove", "stat", "symlink"} {
		t.RawSetString(op, L.NewFunction(func(L *lua.LState) int {
			if r.cfg.opts.NoFS || r.extra.inDraw {
				L.RaiseError("rex.fs.%s: file access is disabled here", op)
			}
			x := fileCall{op: op, path: L.CheckString(1), follow: true}
			arg := 2
			if op == "write" || op == "symlink" {
				x.second = L.CheckString(2)
				arg = 3
			}
			if r.kind == kindConfig && (op != "symlink" && !filepath.IsAbs(x.path) || op == "symlink" && !filepath.IsAbs(x.second)) {
				L.RaiseError("rex.fs.%s: path must be absolute", op)
			}
			if opts, ok := L.Get(arg).(*lua.LTable); ok {
				x.exclusive = lua.LVAsBool(opts.RawGetString("exclusive"))
				x.append = lua.LVAsBool(opts.RawGetString("append"))
				x.follow = opts.RawGetString("follow") != lua.LFalse
			}
			ctx, cancel := r.ioContext()
			defer cancel()
			var value any
			var err error
			r.unlocked(func() {
				if r.cfg.plugin == "" {
					value, err = x.run(ctx)
					return
				}
				// The request owns its arguments. A slow filesystem cannot hold up
				// the plugin runtime beyond its allowed I/O interval.
				type reply struct {
					v any
					e error
				}
				ch := make(chan reply, 1)
				select {
				case pluginIO <- struct{}{}:
				case <-ctx.Done():
					err = ctx.Err()
					return
				}
				go func() { defer func() { <-pluginIO }(); v, e := x.run(ctx); ch <- reply{v, e} }()
				select {
				case res := <-ch:
					value, err = res.v, res.e
				case <-ctx.Done():
					err = ctx.Err()
				}
			})
			if err != nil {
				if os.IsNotExist(err) {
					err = fmt.Errorf("%s: not found", x.path)
				} else if os.IsPermission(err) {
					err = fmt.Errorf("%s: permission denied", x.path)
				}
				return pushResult(L, lua.LNil, err)
			}
			return pushResult(L, ToLua(L, value), nil)
		}))
	}
	return t
}

var pluginIO = make(chan struct{}, 16)

func fileKind(m os.FileMode) string {
	switch {
	case m.IsDir():
		return "directory"
	case m.IsRegular():
		return "file"
	case m&os.ModeSymlink != 0:
		return "symlink"
	default:
		return "other"
	}
}

func (x fileCall) run(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := x.path
	switch x.op {
	case "exists", "stat":
		stat := os.Stat
		if !x.follow {
			stat = os.Lstat
		}
		st, err := stat(path)
		if x.op == "exists" && (err == nil || os.IsNotExist(err)) {
			return err == nil, nil
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"kind":       fileKind(st.Mode()),
			"size":       st.Size(),
			"mtime":      float64(st.ModTime().UnixNano()) / 1e9,
			"executable": st.Mode().IsRegular() && st.Mode()&0111 != 0,
		}, nil
	case "realpath":
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		return filepath.EvalSymlinks(abs)
	case "list":
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		entries, err := f.ReadDir(100001)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if len(entries) > 100000 {
			return nil, fmt.Errorf("too many entries")
		}
		out := make([]any, 0, len(entries))
		for _, e := range entries {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			out = append(out, map[string]any{"name": e.Name(), "kind": fileKind(e.Type())})
		}
		return out, nil
	case "read":
		data, more, err := clientcore.ReadRegularFile(path, maxRepBytes)
		if err != nil {
			return nil, err
		}
		if more {
			return nil, fmt.Errorf("%s: file exceeds %d bytes", path, maxRepBytes)
		}
		return string(data), nil
	case "write":
		if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: not a regular file", path)
		}
		flags := os.O_WRONLY | os.O_CREATE | syscall.O_NONBLOCK
		if x.exclusive {
			flags |= os.O_EXCL
		}
		if x.append {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
		}
		f, err := os.OpenFile(path, flags, 0600)
		if err != nil {
			return nil, err
		}
		_, writeErr := io.Copy(f, strings.NewReader(x.second))
		err = f.Close()
		if writeErr != nil {
			return nil, writeErr
		}
		return true, err
	case "symlink":
		return true, os.Symlink(path, x.second)
	case "mkdir":
		if x.exclusive {
			return true, os.Mkdir(path, 0700)
		}
		return true, os.MkdirAll(path, 0700)
	case "remove":
		return true, os.Remove(path)
	}
	return nil, fmt.Errorf("unknown file operation")
}
