// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// killGrace is how long a timed-out or killed program has between SIGTERM
// and SIGKILL (LUA-EXEC-001).
const killGrace = 2 * time.Second

// execOptions are the options of rex.exec and rex.exec.start.
type execOptions struct {
	cwd      string
	env      map[string]*string // nil value removes the variable
	clearEnv bool
	stdin    *string
	keepIn   bool // exec.start: keep stdin open for h:write
	timeout  time.Duration
	discard  [2]bool // stdout, stderr
	onOut    [2]*lua.LFunction
	detach   bool
}

func (r *runtime) parseExecArgs(L *lua.LState, name string) ([]string, execOptions) {
	if r.extra.inDraw {
		L.RaiseError("cannot run a command while drawing")
	}
	var argv []string
	t, ok := L.Get(1).(*lua.LTable)
	if !ok {
		L.RaiseError("%s: expected an argv table, got %s", name, typeName(L.Get(1)))
	}
	for i := 1; i <= t.Len(); i++ {
		argv = append(argv, lua.LVAsString(L.ToStringMeta(t.RawGetInt(i))))
	}
	if len(argv) == 0 {
		L.RaiseError("%s: argv is empty", name)
	}
	var o execOptions
	opts, _ := L.Get(2).(*lua.LTable)
	if opts == nil {
		return argv, o
	}
	opts.ForEach(func(k, v lua.LValue) {
		switch k.String() {
		case "cwd":
			o.cwd = lua.LVAsString(v)
		case "env":
			if et, ok := v.(*lua.LTable); ok {
				o.env = map[string]*string{}
				et.ForEach(func(ek, ev lua.LValue) {
					if ev == lua.LFalse {
						o.env[ek.String()] = nil
						return
					}
					s := L.ToStringMeta(ev).String()
					o.env[ek.String()] = &s
				})
			}
		case "clear_env":
			o.clearEnv = lua.LVAsBool(v)
		case "stdin":
			if v == lua.LTrue {
				o.keepIn = true
			} else if s, ok := v.(lua.LString); ok {
				str := string(s)
				o.stdin = &str
			}
		case "timeout":
			if n, ok := v.(lua.LNumber); ok && n > 0 {
				o.timeout = time.Duration(float64(n) * float64(time.Second))
			}
		case "stdout", "stderr":
			i := 0
			if k.String() == "stderr" {
				i = 1
			}
			switch x := v.(type) {
			case *lua.LFunction:
				o.onOut[i] = x
			default:
				o.discard[i] = v == lua.LFalse
			}
		case "detach":
			o.detach = lua.LVAsBool(v)
		case "text":
		default:
			if r.kind == kindConfig && r.loading {
				r.diag("warning", fmt.Sprintf("%s: unknown option %q is ignored", name, k.String()))
			}
		}
	})
	return argv, o
}

// proc is a started program.
type proc struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	out, err bytes.Buffer
	mu       sync.Mutex
	done     chan struct{}
	timedOut bool
	waitErr  error
	detach   bool
}

func startProc(argv []string, o execOptions, onChunk func(stream int, data []byte)) (*proc, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.WaitDelay = 2 * killGrace
	cmd.Dir = o.cwd
	if o.clearEnv || o.env != nil {
		env := map[string]string{}
		var order []string
		if !o.clearEnv {
			for _, kv := range os.Environ() {
				k, v, _ := strings.Cut(kv, "=")
				if _, ok := env[k]; !ok {
					order = append(order, k)
				}
				env[k] = v
			}
		}
		for k, v := range o.env {
			if v == nil {
				delete(env, k)
				continue
			}
			if _, ok := env[k]; !ok {
				order = append(order, k)
			}
			env[k] = *v
		}
		cmd.Env = []string{}
		for _, k := range order {
			if v, ok := env[k]; ok {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p := &proc{cmd: cmd, done: make(chan struct{}), detach: o.detach}
	switch {
	case o.keepIn:
		w, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		p.stdin = w
	case o.stdin != nil:
		cmd.Stdin = strings.NewReader(*o.stdin)
	}
	for i, buf := range []*bytes.Buffer{&p.out, &p.err} {
		i, buf := i, buf
		if o.discard[i] {
			continue
		}
		w := writerFunc(func(b []byte) (int, error) {
			p.mu.Lock()
			if onChunk != nil && o.onOut[i] != nil {
				onChunk(i, append([]byte(nil), b...))
			} else {
				buf.Write(b)
			}
			p.mu.Unlock()
			return len(b), nil
		})
		if i == 0 {
			cmd.Stdout = w
		} else {
			cmd.Stderr = w
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	if o.timeout > 0 {
		go func() {
			select {
			case <-p.done:
			case <-time.After(o.timeout):
				p.mu.Lock()
				p.timedOut = true
				p.mu.Unlock()
				p.kill(syscall.SIGTERM)
			}
		}()
	}
	return p, nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// kill signals the program and, if it is still running after killGrace,
// kills it.
func (p *proc) kill(sig syscall.Signal) {
	if p.cmd.Process == nil {
		return
	}
	signal := func(signal syscall.Signal) {
		if attr := p.cmd.SysProcAttr; attr != nil && attr.Setpgid {
			if err := syscall.Kill(-p.cmd.Process.Pid, signal); err == nil {
				return
			}
		}
		_ = p.cmd.Process.Signal(signal)
	}
	signal(sig)
	if sig == syscall.SIGKILL {
		return
	}
	go func() {
		select {
		case <-p.done:
		case <-time.After(killGrace):
			signal(syscall.SIGKILL)
		}
	}()
}

func (p *proc) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// result builds the result table (LUA-EXEC-001): code (-1 when killed by
// a signal), signal, stdout, stderr, timed_out and ok.
func (p *proc) result(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	code := 0
	var sig string
	if ps := p.cmd.ProcessState; ps != nil {
		code = ps.ExitCode()
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = -1
			sig = signalName(ws.Signal())
		}
	}
	p.mu.Lock()
	timedOut := p.timedOut
	out, errb := p.out.String(), p.err.String()
	p.mu.Unlock()
	t.RawSetString("code", lua.LNumber(code))
	if sig != "" {
		t.RawSetString("signal", lua.LString(sig))
	}
	t.RawSetString("stdout", lua.LString(out))
	t.RawSetString("stderr", lua.LString(errb))
	if timedOut {
		t.RawSetString("timed_out", lua.LTrue)
	}
	t.RawSetString("ok", lua.LBool(code == 0 && !timedOut))
	return t
}

var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT", syscall.SIGKILL: "SIGKILL",
	syscall.SIGTERM: "SIGTERM", syscall.SIGUSR1: "SIGUSR1", syscall.SIGUSR2: "SIGUSR2", syscall.SIGPIPE: "SIGPIPE",
	syscall.SIGABRT: "SIGABRT", syscall.SIGALRM: "SIGALRM", syscall.SIGSEGV: "SIGSEGV",
}

func signalName(s syscall.Signal) string {
	if n, ok := signalNames[s]; ok {
		return n
	}
	return fmt.Sprintf("SIG%d", int(s))
}

func parseSignal(v lua.LValue) syscall.Signal {
	switch x := v.(type) {
	case lua.LNumber:
		return syscall.Signal(int(x))
	case lua.LString:
		name := strings.ToUpper(string(x))
		if !strings.HasPrefix(name, "SIG") {
			name = "SIG" + name
		}
		for s, n := range signalNames {
			if n == name {
				return s
			}
		}
	}
	return syscall.SIGTERM
}

func startError(argv0 string, err error) string {
	var ee *exec.Error
	if errors.As(err, &ee) {
		return fmt.Sprintf("%s: %v", argv0, ee.Err)
	}
	return fmt.Sprintf("%s: %v", argv0, err)
}

// execTable builds rex.exec: callable, with start and session members.
func (r *runtime) execTable() *lua.LTable {
	L := r.L
	t := L.NewTable()
	run := func(L *lua.LState) int {
		argv, o := r.parseExecArgs(L, "rex.exec")
		o.keepIn, o.onOut = false, [2]*lua.LFunction{}
		p, err := startProc(argv, o, nil)
		if err != nil {
			L.Push(lua.LNil)
			L.Push(lua.LString(startError(argv[0], err)))
			return 2
		}
		r.waitProc(L, p, 0)
		L.Push(p.result(L))
		return 1
	}
	t.RawSetString("start", L.NewFunction(r.execStart))
	t.RawSetString("session", L.NewFunction(r.execSession)) // execsession.go
	mt := L.NewTable()
	mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
		L.Remove(1) // the table itself
		return run(L)
	}))
	L.SetMetatable(t, mt)
	return t
}

// waitProc waits for p, or until d elapses when d > 0. A cancelled Lua
// context kills the program. Scripts keep handling their own I/O (stream
// callbacks) while they wait; an action lets go of the config's state
// (LUA-ACTION-005). It reports whether p finished.
func (r *runtime) waitProc(L *lua.LState, p *proc, d time.Duration) bool {
	ctx := r.context()
	if lctx := L.Context(); lctx != nil {
		ctx = lctx
	}
	if r.kind == kindConfig {
		var done bool
		r.unlocked(func() { done = waitProcess(ctx, p, d) })
		return done
	}
	var deadline <-chan time.Time
	if d > 0 {
		tm := time.NewTimer(d)
		defer tm.Stop()
		deadline = tm.C
	}
	for {
		var pump <-chan struct{}
		if r.kind == kindScript {
			pump = r.script.wake
		}
		select {
		case <-p.done:
			if r.kind == kindScript {
				r.script.runCallbacks()
			}
			return true
		case <-deadline:
			return false
		case <-pump:
			r.script.runCallbacks()
		case <-ctx.Done():
			p.kill(syscall.SIGKILL)
			<-p.done
			return true
		}
	}
}

// waitProcess is waitProc without Lua: it runs while the config's state
// is free for other actions.
func waitProcess(ctx context.Context, p *proc, d time.Duration) bool {
	var deadline <-chan time.Time
	if d > 0 {
		tm := time.NewTimer(d)
		defer tm.Stop()
		deadline = tm.C
	}
	select {
	case <-p.done:
		return true
	case <-deadline:
		return false
	case <-ctx.Done():
		p.kill(syscall.SIGKILL)
		<-p.done
		return true
	}
}

// execStart implements rex.exec.start (LUA-EXEC-002).
func (r *runtime) execStart(L *lua.LState) int {
	argv, o := r.parseExecArgs(L, "rex.exec.start")
	var onChunk func(int, []byte)
	if r.kind == kindScript && (o.onOut[0] != nil || o.onOut[1] != nil) {
		s := r.script
		onChunk = func(stream int, data []byte) {
			fn := o.onOut[stream]
			s.post(func() {
				s.L.Push(fn)
				s.L.Push(lua.LString(data))
				if err := s.L.PCall(1, 0, nil); err != nil {
					s.reportHandlerError(err)
				}
			})
		}
	}
	p, err := startProc(argv, o, onChunk)
	if err != nil {
		L.Push(lua.LNil)
		L.Push(lua.LString(startError(argv[0], err)))
		return 2
	}
	if !o.detach {
		if r.kind == kindScript {
			r.script.track(p)
		} else {
			// In a config, a non-detached program ends with the action.
			go func(ctx context.Context) {
				if ctx == nil {
					return
				}
				select {
				case <-p.done:
				case <-ctx.Done():
					p.kill(syscall.SIGTERM)
				}
			}(r.ctx)
		}
	}
	h := L.NewTable()
	h.RawSetString("pid", lua.LNumber(p.cmd.Process.Pid))
	method := func(name string, f lua.LGFunction) {
		h.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			if L.Get(1) != h {
				L.RaiseError("h:%s: call it with a colon (h:%s(...))", name, name)
			}
			return f(L)
		}))
	}
	method("wait", func(L *lua.LState) int {
		var d time.Duration
		if n, ok := L.Get(2).(lua.LNumber); ok && n > 0 {
			d = time.Duration(float64(n) * float64(time.Second))
		}
		if !r.waitProc(L, p, d) {
			L.Push(lua.LNil)
			L.Push(lua.LString("timeout"))
			return 2
		}
		L.Push(p.result(L))
		return 1
	})
	method("write", func(L *lua.LState) int {
		if p.stdin == nil {
			L.Push(lua.LNil)
			L.Push(lua.LString("stdin is not open: start the program with stdin = true"))
			return 2
		}
		data := L.CheckString(2)
		var err error
		// A full pipe blocks the write; an action lets others run meanwhile.
		r.unlocked(func() { _, err = io.WriteString(p.stdin, data) })
		if err != nil {
			L.Push(lua.LNil)
			L.Push(lua.LString(err.Error()))
			return 2
		}
		L.Push(lua.LTrue)
		return 1
	})
	method("close_stdin", func(L *lua.LState) int {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		return 0
	})
	method("kill", func(L *lua.LState) int {
		sig := syscall.SIGTERM
		if L.GetTop() >= 2 {
			sig = parseSignal(L.Get(2))
		}
		p.kill(sig)
		return 0
	})
	method("running", func(L *lua.LState) int {
		L.Push(lua.LBool(p.running()))
		return 1
	})
	L.Push(h)
	return 1
}
