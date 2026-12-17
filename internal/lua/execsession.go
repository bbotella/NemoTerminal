// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

// rex.exec.session (LUA-EXEC-003..006): run a command in a hidden terminal
// of the session, through the user's login shell, and read back what the
// terminal shows. Everything goes through ordinary API calls, so it works
// the same in actions (in-process) and in scripts (over the connection).

const (
	// sessionExecTimeout is the default time the command has to exit.
	sessionExecTimeout = 10 * time.Second
	// sessionExecLabel labels the hidden terminal, for people listing
	// blocks (nemo-choice). The server knows it by the ephemeral option.
	sessionExecLabel = "exec.session"
	// sessionExecPage is the most text one format or blob_read reply asks for.
	sessionExecPage = 983040
	// sessionExecPoll bounds the wait between two looks at the command.
	sessionExecPoll = 100 * time.Millisecond
	// sessionExecCleanup bounds closing the terminal after the run ended.
	sessionExecCleanup = 5 * time.Second
)

// sessionExecScript runs in the hidden terminal once the login shell has
// read its startup files. Its arguments are the variables to change (NAME=VALUE
// to set, -NAME to remove), "--", then the command. It applies them, so
// they win over the startup files, erases the screen and the scrollback, so
// whatever the startup files printed is gone, and replaces itself with the
// command, which keeps the shell's PATH.
const sessionExecScript = `while [ $# -gt 0 ]; do
case $1 in
--) shift; break ;;
-*) unset "${1#-}" ;;
*) export "$1" ;;
esac
shift
done
printf '\033[H\033[2J\033[3J'
exec "$@"`

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sessionExecOptions are the options of rex.exec.session.
type sessionExecOptions struct {
	cwd         string
	blockID     string
	blockSess   string
	env         map[string]*string // nil value removes the variable
	interactive bool
	timeout     time.Duration
	maxBytes    int
}

// sessionExecResult is what the run produced.
type sessionExecResult struct {
	code      int
	output    string
	timedOut  bool
	truncated bool
}

// sessionExecRunner holds what one run needs: how to call the server and
// how to wait between looks.
type sessionExecRunner struct {
	ctx   context.Context
	call  func(ctx context.Context, method string, payload any) (json.RawMessage, error)
	pause func(d time.Duration) error
}

// command builds the argv the hidden terminal starts through the shell.
func (o sessionExecOptions) command(argv []string) []string {
	cmd := []string{"/bin/sh", "-c", sessionExecScript, "nemo-exec"}
	for _, k := range []string{"PAGER", "GIT_PAGER"} {
		if _, set := o.env[k]; !set {
			cmd = append(cmd, k+"=cat")
		}
	}
	keys := make([]string, 0, len(o.env))
	for k := range o.env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := o.env[k]; v == nil {
			cmd = append(cmd, "-"+k)
		} else {
			cmd = append(cmd, k+"="+*v)
		}
	}
	cmd = append(cmd, "--")
	return append(cmd, argv...)
}

func (x *sessionExecRunner) blockMethod(ctx context.Context, sessionID, blockID, method string, args any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	return x.call(ctx, "block.method", map[string]any{"session_id": sessionID, "block_id": blockID, "method": method, "args": args})
}

// run carries out one rex.exec.session call. An error means the command
// never ran (or the run was cancelled).
func (x *sessionExecRunner) run(sessionID string, argv []string, o sessionExecOptions) (*sessionExecResult, error) {
	cwd := o.cwd
	if cwd == "" && o.blockID != "" {
		bs := o.blockSess
		if bs == "" {
			bs = sessionID
		}
		dir, err := x.blockDir(bs, o.blockID)
		if err != nil {
			return nil, err
		}
		cwd = dir
	}
	options := map[string]any{
		"command": o.command(argv),
		"exit":    map[string]any{"on_completion": false},
		// Never saved, so a crash does not bring it back as a stray shell
		// (TREE-DETACHED-003).
		"ephemeral": true,
	}
	if o.interactive {
		options["interactive"] = true
	}
	if cwd != "" {
		options["cwd"] = cwd
	}
	raw, err := x.call(x.ctx, "session.new_block", map[string]any{
		"session_id": sessionID, "flavor": "com.superlogical.terminal.shell", "label": sessionExecLabel, "options": options,
	})
	if err != nil {
		return nil, err
	}
	var nb struct {
		BlockID string `json:"block_id"`
	}
	if json.Unmarshal(raw, &nb) != nil || nb.BlockID == "" {
		return nil, errors.New("the server did not say which terminal it created")
	}
	defer func() {
		// The terminal goes away however the run ends: the command
		// exited, timed out, or the action or script was stopped.
		ctx, cancel := context.WithTimeout(context.Background(), sessionExecCleanup)
		defer cancel()
		_, _ = x.call(ctx, "block.close", map[string]any{"session_id": sessionID, "block_id": nb.BlockID})
	}()
	res := &sessionExecResult{code: -1}
	timeout := o.timeout
	if timeout <= 0 {
		timeout = sessionExecTimeout
	}
	deadline := time.Now().Add(timeout)
	delay := 10 * time.Millisecond
	for {
		raw, err := x.blockMethod(x.ctx, sessionID, nb.BlockID, "process", nil)
		if err != nil {
			if x.ctx.Err() != nil {
				return nil, x.ctx.Err()
			}
			// The terminal went away under the command (a client closed
			// it): it ran, but how it ended is unknown.
			return res, nil
		}
		var p struct {
			LastExit *struct {
				ExitCode int `json:"exit_code"`
			} `json:"last_exit"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.LastExit != nil {
			res.code = p.LastExit.ExitCode
			break
		}
		left := time.Until(deadline)
		if left <= 0 {
			res.timedOut = true
			break
		}
		if err := x.pause(min(delay, left)); err != nil {
			return nil, err
		}
		delay = min(2*delay, sessionExecPoll)
	}
	res.output, res.truncated = x.output(sessionID, nb.BlockID, o.maxBytes)
	return res, nil
}

// output reads the terminal's text, without colors, soft wraps joined and
// line ends trimmed, cut at maxBytes when that is positive.
func (x *sessionExecRunner) output(sessionID, blockID string, maxBytes int) (string, bool) {
	raw, err := x.blockMethod(x.ctx, sessionID, blockID, "format",
		map[string]any{"format": "text", "trim": true, "unwrap": true, "max_bytes": sessionExecPage})
	if err != nil {
		return "", false
	}
	var f struct {
		Content string `json:"content"`
		ID      int    `json:"id"`
		EOF     bool   `json:"eof"`
	}
	_ = json.Unmarshal(raw, &f)
	var b strings.Builder
	b.WriteString(f.Content)
	for !f.EOF && f.ID != 0 && (maxBytes <= 0 || b.Len() <= maxBytes) {
		raw, err := x.blockMethod(x.ctx, sessionID, blockID, "blob_read",
			map[string]any{"id": f.ID, "offset": b.Len(), "max_bytes": sessionExecPage})
		if err != nil {
			break
		}
		var page struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		_ = json.Unmarshal(raw, &page)
		if page.Data == "" {
			break
		}
		b.WriteString(page.Data)
		f.EOF = page.EOF
	}
	out := b.String()
	if maxBytes > 0 && len(out) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		return out[:cut], true
	}
	return out, false
}

// blockDir is the working directory of the program in a terminal: the
// directory it last reported (pwd), else the current directory of its
// foreground process, else that of the program the terminal started.
func (x *sessionExecRunner) blockDir(sessionID, blockID string) (string, error) {
	raw, err := x.blockMethod(x.ctx, sessionID, blockID, "pwd", nil)
	if err != nil {
		return "", err
	}
	var p struct {
		Pwd string `json:"pwd"`
	}
	_ = json.Unmarshal(raw, &p)
	if dir := reportedDir(p.Pwd); dir != "" {
		return dir, nil
	}
	raw, err = x.blockMethod(x.ctx, sessionID, blockID, "process", nil)
	if err != nil {
		return "", err
	}
	var pr struct {
		Foreground *struct {
			Cwd string `json:"cwd"`
		} `json:"foreground"`
		Child *struct {
			Cwd string `json:"cwd"`
		} `json:"child"`
	}
	_ = json.Unmarshal(raw, &pr)
	if pr.Foreground != nil && pr.Foreground.Cwd != "" {
		return pr.Foreground.Cwd, nil
	}
	if pr.Child != nil && pr.Child.Cwd != "" {
		return pr.Child.Cwd, nil
	}
	return "", nil
}

// reportedDir turns a reported directory (a file:// URL or a plain path)
// into a path, or "" when it is neither.
func reportedDir(v string) string {
	if strings.HasPrefix(v, "/") {
		return v
	}
	if u, err := url.Parse(v); err == nil && u.Scheme == "file" && strings.HasPrefix(u.Path, "/") {
		return u.Path
	}
	return ""
}

// parseSessionExecArgs reads rex.exec.session's argv and options.
func (r *runtime) parseSessionExecArgs(L *lua.LState) ([]string, sessionExecOptions) {
	const name = "rex.exec.session"
	t, ok := L.Get(1).(*lua.LTable)
	if !ok {
		L.RaiseError("%s: expected an argv table, got %s", name, typeName(L.Get(1)))
	}
	var argv []string
	for i := 1; i <= t.Len(); i++ {
		argv = append(argv, lua.LVAsString(L.ToStringMeta(t.RawGetInt(i))))
	}
	if len(argv) == 0 {
		L.RaiseError("%s: argv is empty", name)
	}
	var o sessionExecOptions
	opts, _ := L.Get(2).(*lua.LTable)
	if opts == nil {
		return argv, o
	}
	opts.ForEach(func(k, v lua.LValue) {
		switch k.String() {
		case "cwd":
			o.cwd = lua.LVAsString(v)
		case "block":
			if h := handleOf(v); h != nil {
				o.blockID, o.blockSess = h.id, h.sessionID
			} else if s, ok := v.(lua.LString); ok {
				o.blockID = string(s)
			}
		case "env":
			if et, ok := v.(*lua.LTable); ok {
				o.env = map[string]*string{}
				et.ForEach(func(ek, ev lua.LValue) {
					key := ek.String()
					if !envName.MatchString(key) {
						L.RaiseError("%s: %q is not a valid environment variable name", name, key)
					}
					if ev == lua.LFalse {
						o.env[key] = nil
						return
					}
					s := L.ToStringMeta(ev).String()
					o.env[key] = &s
				})
			}
		case "interactive":
			o.interactive = lua.LVAsBool(v)
		case "timeout":
			if n, ok := v.(lua.LNumber); ok && n > 0 {
				o.timeout = time.Duration(float64(n) * float64(time.Second))
			}
		case "max_bytes":
			if n, ok := v.(lua.LNumber); ok && n > 0 {
				o.maxBytes = int(n)
			}
		}
	})
	return argv, o
}

// execSession implements rex.exec.session(argv[, opts]).
func (r *runtime) execSession(L *lua.LState) int {
	argv, o := r.parseSessionExecArgs(L)
	fail := func(msg string) int {
		L.Push(lua.LNil)
		L.Push(lua.LString("rex.exec.session: " + msg))
		return 2
	}
	if r.kind == kindConfig && r.loading {
		msg := "the configuration file cannot run a command in a session while it loads"
		r.diag("warning", "rex.exec.session: "+msg)
		return fail(msg)
	}
	c := r.apiCaller()
	if c == nil {
		return fail("there is no server to run the command on")
	}
	sessionID := r.sessionID()
	if sessionID == "" {
		return fail("there is no session to run the command in")
	}
	ctx := r.context()
	if lctx := L.Context(); lctx != nil {
		ctx = lctx
	}
	x := &sessionExecRunner{ctx: ctx}
	var res *sessionExecResult
	var err error
	if r.kind == kindConfig {
		// The whole run waits without the config's state, so other
		// actions and keys go on meanwhile (LUA-ACTION-005).
		x.call = func(ctx context.Context, method string, payload any) (json.RawMessage, error) {
			return callCtx(ctx, c, method, payload)
		}
		x.pause = func(d time.Duration) error { return sleepCtx(ctx, d) }
		r.unlocked(func() { res, err = x.run(sessionID, argv, o) })
	} else {
		x.call = c.Call
		x.pause = func(d time.Duration) error { return r.script.pause(ctx, d) }
		res, err = x.run(sessionID, argv, o)
	}
	if err != nil {
		return fail(err.Error())
	}
	t := L.NewTable()
	t.RawSetString("code", lua.LNumber(res.code))
	t.RawSetString("output", lua.LString(res.output))
	t.RawSetString("timed_out", lua.LBool(res.timedOut))
	t.RawSetString("truncated", lua.LBool(res.truncated))
	t.RawSetString("ok", lua.LBool(res.code == 0 && !res.timedOut))
	L.Push(t)
	return 1
}

// sleepCtx waits d, or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pause waits d on the script's goroutine, running the output callbacks
// of programs started with rex.exec.start meanwhile.
func (s *Script) pause(ctx context.Context, d time.Duration) error {
	tm := time.NewTimer(d)
	defer tm.Stop()
	for {
		select {
		case <-tm.C:
			return nil
		case <-s.wake:
			s.runCallbacks()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
