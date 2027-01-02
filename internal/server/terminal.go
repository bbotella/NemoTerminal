// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osc/resume"
	"github.com/bbotella/NemoTerminal/internal/persist"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/creack/pty"
)

// TerminalOptions are the options of a terminal block (spec/api block
// creator flavors).
type TerminalOptions struct {
	theme   *persist.Theme // restored only
	Command []string       `json:"command,omitempty"`
	// Shell runs Command through that shell; "none" starts it directly
	// (TERM-SHELL-001). Empty means $SHELL.
	Shell string `json:"shell,omitempty"`
	// Login (default true) starts the shell as a login shell.
	Login *bool `json:"login,omitempty"`
	// Interactive also reads the shell's interactive startup files; it needs
	// a Command run through a shell.
	Interactive bool              `json:"interactive,omitempty"`
	Cwd         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Exit        *struct {
		OnCompletion *bool `json:"on_completion,omitempty"`
	} `json:"exit,omitempty"`
	// Ephemeral (nemo-only, honoured by session.new_block) marks a block
	// that lives for one task, such as a rex.exec.session run: it is never
	// saved (TREE-DETACHED-003, PERSIST-RESTORE-005).
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// ExitInfo describes how the program ended (TERM-EXIT-001).
type ExitInfo struct {
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
}

// termBlock runs one program on a PTY and keeps its terminal state.
type termBlock struct {
	ui        *panel
	shellPath string // explicitly selected interactive shell, for restoration
	srv       *Server
	block     *Block
	cmd       *exec.Cmd
	ptmx      *terminalDevice
	// tty is the server's own handle on the program's side of the PTY,
	// kept until the program's last output has been read (pty.go).
	tty     *os.File
	ttyOnce sync.Once
	vt      vt.Terminal
	token   string // OSC7577_TOKEN of this pane

	closeOnExit bool

	// sizeMu orders size changes made for clients (TERM-RESIZE-005).
	sizeMu  sync.Mutex
	themeMu sync.Mutex
	theme   atomic.Pointer[persist.Theme]

	mu         sync.Mutex
	generation int // process_changed generation (TERM-PROCESS-002)
	lastExit   *ExitInfo
	exited     bool
	unfocused  bool // after a focus out event (TERM-EVENT-002)
	// lastMouse is the cell of the last mouse report, against which motion
	// in the same cell is dropped (TERM-EVENT-004).
	lastMouse    [2]int
	hasLastMouse bool
	readerDone   chan struct{}
	procDone     chan struct{} // closed once the process is reaped
	inputs       chan writeReq // to writeLoop, which owns PTY writes

	// outMu orders VT updates with data stream subscribers (data.go).
	outMu   sync.Mutex
	subs    map[*subscriber]bool
	outDone bool
	ended   bool // the block is closing: no new rex.data.terminal.v1 connections
	// For rex.data.terminal.v1 (data_rex.go): where the output stream is,
	// and whether in-band events wait for it to leave a sequence.
	esc           escTracker
	eventsWaiting bool
	eventTimer    bool
	// The cell size in pixels last given with a resize (TERM-RESIZE-001);
	// 0 means the default, 8×16.
	cellW, cellH atomic.Uint32

	// Program status (status.go); scanner is used only by readLoop.
	scanner    oscScanner
	coalesce   coalescer // program-driven events (TERM-RATE-001)
	statusMu   sync.Mutex
	status     *statusState
	statusDone bool

	// Program resume (resume.go).
	resumeOnce sync.Once
	resumeSt   *resumeState
	shellKind  string // quoting style of the pane's shell, "" if not a known shell

	// pwd, title, stored results, clipboard and ports (termext.go).
	ext termExt

	// The size last set, which the PTY has (the grid may be smaller).
	reqCols, reqRows atomic.Int32
	closeOnce        sync.Once
	killOnce         sync.Once
	// fdMu guards raw uses of the PTY descriptor (ioctls) against close, so
	// a reused descriptor number is never touched.
	fdMu     sync.RWMutex
	fdClosed bool
}

// Kill escalation and write limits (TERM-CLOSE-001, TERM-WRITE-002).
const (
	killGrace    = time.Second
	writeTimeout = 5 * time.Second
	reapWait     = 3 * time.Second
)

// startTerminal spawns the block's program (TERM-SPAWN-001, TERM-ENV-001).
// Called with s.mu held; it must not emit events itself.
func (s *Server) startTerminal(b *Block, sess *Session, opts TerminalOptions) error {
	t := &termBlock{srv: s, block: b, closeOnExit: true, readerDone: make(chan struct{}), procDone: make(chan struct{}), inputs: make(chan writeReq, 16)}
	if opts.Exit != nil && opts.Exit.OnCompletion != nil {
		t.closeOnExit = *opts.Exit.OnCompletion
	}
	// The program starts in its directory, or in the home directory when
	// none is given or the one given is not a directory (observed); PWD
	// names it, and the program is found from there with the pane's own
	// PATH (TERM-SPAWN-001).
	// A relative directory is taken from the server's own working
	// directory, and PWD is the directory as given, relative too
	// (observed).
	home, _ := os.UserHomeDir()
	dir, pwd := opts.Cwd, opts.Cwd
	if dir != "" && !filepath.IsAbs(dir) {
		if wd, err := os.Getwd(); err == nil {
			dir = joinRaw(wd, dir)
		}
	}
	if fi, err := os.Stat(dir); dir == "" || err != nil || !fi.IsDir() {
		dir, pwd = home, home
	}
	// Without restore nothing could be resumed, so panes get no token and
	// every resume report is ignored (OSC7577-TOKEN-006, observed).
	if s.cfg.Restore {
		var err error
		if t.token, err = resume.NewToken(); err != nil {
			return err
		}
	}
	env := s.childEnv(b, sess, opts.Env, t.token, pwd)
	pathEnv := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && envKey(k) == "PATH" {
			pathEnv = v // the last one wins, as for the program
		}
	}
	path, args, shellKind, err := spawnArgsWith(opts, func(name string) (string, error) {
		return lookPathIn(name, dir, pathEnv)
	})
	if err != nil {
		s.agent.terminalGone(b.ID)
		return err
	}
	if len(opts.Command) == 0 && opts.Shell != "" {
		t.shellPath = path
	}
	t.shellKind = shellKind
	argv := args
	cmd := exec.Command(path, args[1:]...)
	cmd.Args[0] = args[0]
	cmd.Dir = dir
	cmd.Env = env
	t.vt = vt.New(vt.Options{
		Cols: 80, Rows: 24,
		Replies: replyWriter{t},
		Engine:  s.engine(),
	})
	if opts.theme != nil {
		_ = t.applyTheme(opts.theme)
	}
	ptmx, tty, err := startPTY(cmd, winsize(80, 24, 8, 16))
	if err != nil {
		t.vt.Close()
		s.agent.terminalGone(b.ID)
		return fmt.Errorf("starting %q: %w", argv[0], err)
	}
	t.cmd, t.ptmx, t.tty = cmd, ptmx, tty
	b.term = t
	go t.readLoop()
	go t.waitLoop()
	go t.writeLoop()
	go t.watchProcess()
	go t.watchPorts()
	return nil
}

// The scripts a shell runs to start a command: each replaces the shell with
// the command, so the command keeps the shell's process (TERM-SHELL-001).
// Keep arguments independent of the positional parameters in startup
// files. Fish has no $0 and takes its arguments in $argv.
const fishRunScript = `exec $argv`

// shellKind is the quoting style of a shell, from its name or, for a link
// such as /bin/sh, the name of the file it points to. It is "" for a shell
// nemo cannot hand a command to safely (csh, tcsh, elvish, ...).
func shellKind(path string) string {
	if runtime.GOOS == "windows" {
		return windowsShellKind(path)
	}
	if k := shellKinds[strings.TrimPrefix(baseName(path), "-")]; k != "" {
		if k == "nu" && !nativeNu(path) {
			return ""
		}
		return k
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		k := shellKinds[baseName(real)]
		if k == "nu" && !nativeNu(real) {
			return ""
		}
		return k
	}
	return ""
}

// spawnArgs works out what a terminal block starts (TERM-SPAWN-001,
// TERM-SHELL-001): the executable's path, its argv (argv[0] included) and,
// for an interactive shell, the shell's kind for resume.
func spawnArgs(opts TerminalOptions) (path string, argv []string, kind string, err error) {
	return spawnArgsWith(opts, lookPath)
}

// spawnArgsWith is spawnArgs finding executables with lookPath.
func spawnArgsWith(opts TerminalOptions, lookPath func(string) (string, error)) (path string, argv []string, kind string, err error) {
	login := opts.Login == nil || *opts.Login
	command := opts.Command
	if opts.Interactive && (len(command) == 0 || opts.Shell == "none") {
		return "", nil, "", errors.New("shell options: interactive is only for a command started through a shell")
	}
	shell := opts.Shell
	if runtime.GOOS == "windows" {
		return windowsSpawn(opts, lookPath)
	}
	if shell == "" {
		if shell = os.Getenv("SHELL"); shell == "" {
			shell = "/bin/sh"
		}
	}
	if len(command) == 0 {
		// The interactive shell itself.
		if path, err = lookPath(shell); err != nil {
			return "", nil, "", err
		}
		argv0 := baseName(shell)
		if login {
			argv0 = "-" + argv0 // a login shell, as a terminal starts it
		}
		return path, []string{argv0}, shellKind(path), nil
	}
	direct := func() (string, []string, string, error) {
		p, err := lookPath(command[0])
		if err != nil {
			return "", nil, "", err
		}
		argv0 := p
		if opts.Login != nil && *opts.Login {
			argv0 = "-" + baseName(command[0])
		}
		return p, append([]string{argv0}, command[1:]...), "", nil
	}
	if shell == "none" {
		return direct()
	}
	if path, err = lookPath(shell); err != nil {
		return "", nil, "", err
	}
	var script []string
	switch shellKind(path) {
	case "posix":
		script = []string{"-c", "exec " + shellLine("posix", command), "nemo-run"}
		command = nil
	case "nu":
		if !login && !opts.Interactive {
			return direct()
		}
		// Nu loads login.nu, env.nu and config.nu with -l. Running
		// a command does not need an interactive REPL.
		return path, []string{baseName(shell), "-l", "-c", "exec ...[" + nuWords(command) + "]"}, "", nil
	case "fish":
		script = []string{"-c", fishRunScript}
	default:
		// A shell whose syntax nemo cannot rely on (the csh family,
		// elvish, unknown ones): the command starts directly,
		// without startup files, as the reference does for csh and tcsh.
		// interactive then has nothing to apply to.
		return direct()
	}
	argv = []string{baseName(shell)}
	if login {
		argv = append(argv, "-l")
	}
	if opts.Interactive {
		argv = append(argv, "-i")
	}
	argv = append(argv, script...)
	return path, append(argv, command...), "", nil
}

// lookPathIn finds an executable as the program's own exec would: a name
// with a slash from dir, another one in pathEnv's absolute directories, with
// an error that names the search path (TERM-SPAWN-001).
// joinRaw puts rel after dir without cleaning the result: a ".." after a
// symbolic link then goes up from where the link leads, as the kernel
// resolves it, not lexically (TERM-SPAWN-001, observed).
func joinRaw(dir, rel string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, rel)
	}
	return strings.TrimSuffix(dir, "/") + "/" + rel
}

func lookPathIn(name, dir, pathEnv string) (string, error) {
	if runtime.GOOS == "windows" {
		return windowsLookPath(name, dir, pathEnv, os.Getenv("PATHEXT"))
	}
	if strings.Contains(name, "/") {
		// A relative name must exist at the cleaned path, but runs as
		// given from the directory, so the kernel resolves a ".." after a
		// link and a script sees the name as typed in $0; an absolute
		// name is checked as given (observed).
		p, check := name, name
		if !filepath.IsAbs(p) {
			check = filepath.Join(dir, p)
		}
		if err := executable(check); err != nil {
			return "", fmt.Errorf("executable %q cannot be run: %v", name, err)
		}
		return p, nil
	}
	for _, d := range filepath.SplitList(pathEnv) {
		// Relative entries are not searched (observed).
		if !filepath.IsAbs(d) {
			continue
		}
		if p := filepath.Join(d, name); executable(p) == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("executable %q not found in PATH %q", name, pathEnv)
}

// executable reports why p cannot be run, or nil.
func executable(p string) error {
	fi, err := os.Stat(p)
	if err != nil {
		if u := errors.Unwrap(err); u != nil {
			return u
		}
		return err
	}
	if fi.IsDir() {
		return syscall.EISDIR
	}
	if runtime.GOOS != "windows" && fi.Mode()&0o111 == 0 {
		return syscall.EACCES
	}
	return nil
}

// lookPath finds an executable, with an error that names the search path.
func lookPath(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		if strings.Contains(name, "/") {
			return "", fmt.Errorf("executable %q cannot be run: %v", name, errors.Unwrap(err))
		}
		return "", fmt.Errorf("executable %q not found in PATH %q", name, os.Getenv("PATH"))
	}
	return p, nil
}

// creationError is the error of a block that could not be created.
func creationError(flavor string, err error) *proto.Error {
	return proto.Errorf("bad_request", "creating %q: %v", flavor, err)
}

func baseName(p string) string {
	if runtime.GOOS == "windows" {
		return filepath.Base(p)
	}
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// childEnv builds the program's environment (TERM-ENV-001).
func (s *Server) childEnv(b *Block, sess *Session, extra map[string]string, token, dir string) []string {
	var env []string
	browser := os.Getenv("NEMO_BROWSER")
	if browser == "" {
		browser = os.Getenv("REX_BROWSER")
	}
	_, provided := extra["BROWSER"]
	if _, ok := os.LookupEnv("BROWSER"); !ok && !provided && browser != "off" {
		env = append(env, "BROWSER="+s.browserProgram())
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		k = envKey(k)
		// The terminal-type override is kept, so a server started inside
		// a pane makes the same choice (TI-PICK-003).
		if (strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_")) && k != "REX_TERM" && k != "NEMO_TERM" && k != "REX_APP" && k != "NEMO_APP" ||
			outerTerminalVar(k) || k == resume.EnvToken || k == "SSH_AUTH_SOCK" && s.agent != nil || k == "PWD" || k == "SHLVL" {
			continue
		}
		env = append(env, kv)
	}
	// PWD names the directory the program starts in (TERM-ENV-001).
	if dir != "" {
		env = append(env, "PWD="+dir)
	}
	// Every terminal reaches its session's agent through its own link; a
	// client-supplied SSH_AUTH_SOCK, appended after, wins (FWD-AGENT-001).
	if link := s.agent.terminal(b.ID, sess.ID); link != "" {
		env = append(env, "SSH_AUTH_SOCK="+link)
	}
	// Client-supplied variables cannot replace the pane's identity or its
	// resume secret (TERM-ENV-001, OSC7577-TOKEN-004).
	for k, v := range extra {
		// PWD names the directory the program starts in, whatever the
		// client sends (TERM-ENV-001, observed).
		if reservedEnv(k) || envKey(k) == "PWD" && dir != "" || strings.ContainsAny(k, "=\x00") || k == "" {
			continue
		}
		env = append(env, k+"="+v)
	}
	ep := s.endpoint.String()
	term := s.cfg.Term
	if term == "" {
		term = "xterm-256color"
	}
	env = append(env,
		"TERM="+term,
		"COLORTERM=truecolor",
		"REX_BLOCK="+b.ID, "NEMO_BLOCK="+b.ID,
		"REX_SESSION="+sess.ID, "NEMO_SESSION="+sess.ID,
		"REX_SERVER="+ep, "NEMO_SERVER="+ep,
	)
	if name, version := s.termProgram(); name != "" {
		env = append(env, "TERM_PROGRAM="+name)
		if version != "" {
			env = append(env, "TERM_PROGRAM_VERSION="+version)
		}
	}
	if token != "" {
		env = append(env, resume.EnvToken+"="+token)
	}
	return env
}

func envKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}
func reservedEnv(k string) bool {
	switch envKey(k) {
	case "REX_BLOCK", "NEMO_BLOCK", "REX_SESSION", "NEMO_SESSION", "REX_SERVER", "NEMO_SERVER", resume.EnvToken,
		"TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION":
		return true
	}
	return false
}

// replyWriter sends emulator replies back to the program.
type replyWriter struct{ t *termBlock }

func (r replyWriter) Write(p []byte) (int, error) { return r.t.write(p) }

func (t *termBlock) write(p []byte) (int, error) {
	if t.ui != nil {
		return t.ui.input(p)
	}
	if t.ptmx == nil {
		return 0, errors.New("terminal not running")
	}
	// A program that stops reading must cost only this request
	// (TERM-WRITE-002). PTYs do not support deadlines on every platform,
	// so a writer goroutine does the blocking writes, in order.
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	n, err := t.writeCtx(ctx, p)
	if errors.Is(err, context.DeadlineExceeded) {
		return n, errWriteTimeout
	}
	return n, err
}

// writeCtx writes p, waiting as long as ctx allows. The interactive data
// stream uses it without a deadline, which gives backpressure: the client's
// frames are not read while the program does not read its input.
func (t *termBlock) writeCtx(ctx context.Context, p []byte) (int, error) {
	if t.ui != nil {
		return t.ui.input(p)
	}
	if t.ptmx == nil {
		return 0, errors.New("terminal not running")
	}
	req := writeReq{data: p, done: make(chan error, 1), cancelled: new(atomic.Bool)}
	select {
	case t.inputs <- req:
	case <-t.procDone:
		return 0, errors.New("terminal not running")
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	select {
	case err := <-req.done:
		if err != nil {
			return 0, err
		}
		return len(p), nil
	case <-ctx.Done():
		// Not written yet: skip it. Already being written: it completes.
		req.cancelled.Store(true)
		return 0, ctx.Err()
	}
}

// tryWrite queues p without waiting; it is dropped when the input queue is
// full or the program has ended.
func (t *termBlock) tryWrite(p []byte) {
	if t.ptmx == nil {
		return
	}
	select {
	case t.inputs <- writeReq{data: p, done: make(chan error, 1)}:
	default:
	}
}

type writeReq struct {
	data      []byte
	done      chan error
	cancelled *atomic.Bool // set when the caller gave up; nil for none
}

// writeLoop feeds the PTY. It ends when the PTY closes.
func (t *termBlock) writeLoop() {
	for {
		select {
		case req := <-t.inputs:
			// A request whose caller timed out is not written late,
			// after newer input (TERM-WRITE-002).
			if req.cancelled != nil && req.cancelled.Load() {
				req.done <- errWriteTimeout
				continue
			}
			_, err := t.ptmx.Write(req.data)
			t.noteActivity()
			req.done <- err
			if err != nil {
				return
			}
		case <-t.procDone:
			return
		}
	}
}

var errWriteTimeout = errors.New("the program is not reading its input")

func (t *termBlock) readLoop() {
	defer close(t.readerDone)
	buf := make([]byte, 32*1024)
	var pace readPacer
	for {
		n, err := t.ptmx.Read(buf)
		if n > 0 {
			t.outMu.Lock()
			_, _ = t.vt.Write(buf[:n])
			t.fanout(buf[:n])
			t.outMu.Unlock()
			t.noteActivity()
			t.scanStatus(buf[:n])
			if d := pace.after(n, time.Now()); d > 0 {
				time.Sleep(d)
			}
		}
		if err != nil {
			return
		}
	}
}

// readPacer says how long to wait before reading a PTY again. A program
// writing to a terminal is usually line buffered: read at once, the PTY
// gives a line (a few bytes) per read, and the reads cost more CPU than
// the output itself. A short pause after a small read lets the next lines
// gather. It comes after the output read is handled, so an echo is never
// delayed. A PTY holds about 1 KiB (macOS) to 4 KiB (Linux), so a fast
// writer would fill it during a pause and wait: when reads after pauses
// come back nearly full fastReads times running, the pause is cut to
// fastPause for a while. (A line-at-a-time writer such as seq gathers
// about 300 bytes in a pause, and only rarely a full PTY.) On an M1 this
// takes the server's CPU for printing 3M short lines from 4.6 s to 0.7 s,
// and for 86 MiB of base64 from 2.0 s to 1.1 s.
type readPacer struct {
	paused   bool      // the last read followed a pause
	full     int       // reads after pauses that came back nearly full, running
	fastTill time.Time // pauses are fastPause before this
}

const (
	smallRead = 512                   // a read this short may be followed by a pause
	fullRead  = 1000                  // a read this long after a pause means a fast writer
	readPause = 20 * time.Microsecond // the pause
	fastPause = 5 * time.Microsecond  // the pause for a fast writer
	fastReads = 3                     // nearly full reads after pauses that mean a fast writer
	fastSpell = 10 * time.Millisecond // how long a fast writer gets the short pause
)

func (p *readPacer) after(n int, now time.Time) time.Duration {
	if p.paused {
		if n >= fullRead {
			p.full++
		} else {
			p.full = 0
		}
		if p.full >= fastReads {
			p.full, p.fastTill = 0, now.Add(fastSpell)
		}
	}
	p.paused = false
	switch {
	case n >= smallRead:
		return 0
	case now.Before(p.fastTill):
		return fastPause
	}
	p.paused = true
	return readPause
}

// waitLoop reports the exit after the last output has been read
// (TERM-EXIT-001).
func (t *termBlock) waitLoop() {
	err := t.cmd.Wait()
	close(t.procDone)
	info := &ExitInfo{}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			info.ExitCode = -1
		} else {
			info.ExitCode = ee.ExitCode()
		}
		info.Error = err.Error()
	default:
		info.ExitCode = -1
		info.Error = err.Error()
	}
	// The program is gone: let go of the server's handle on its side of
	// the PTY, so that the reader sees the end once no background job holds
	// it either (startPTY, TERM-EXIT-001).
	t.closeTTY()
	// Background jobs can keep the PTY open; give the reader a moment to
	// drain what the program wrote, then stop waiting.
	select {
	case <-t.readerDone:
	case <-time.After(500 * time.Millisecond):
	}
	t.mu.Lock()
	t.exited = true
	t.lastExit = info
	t.mu.Unlock()
	t.endOutput()
	t.statusOnExit()
	t.srv.onChildExit(t.block, info)
}

// watchProcess reports foreground process changes as process_changed
// events with an increasing generation (TERM-PROCESS-002). The PTY has no
// change notification, so it polls.
func (t *termBlock) watchProcess() {
	t.mu.Lock()
	t.generation = 1 // announced with the block
	t.mu.Unlock()
	last := 0
	tick := time.NewTicker(procPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-t.readerDone:
			return
		case <-tick.C:
		}
		t.mu.Lock()
		exited := t.exited
		t.mu.Unlock()
		if exited {
			return
		}
		fg := t.foreground()
		if fg <= 0 || fg == last {
			continue
		}
		last = fg
		hint := ""
		if fg == t.cmd.Process.Pid {
			hint = t.cmd.Args[0]
		}
		info := procInfo(fg, hint)
		t.mu.Lock()
		t.generation++
		gen := t.generation
		t.mu.Unlock()
		t.srv.blockEvent(t.block, "process_changed", o("generation", gen, "foreground", info))
	}
}

const procPollInterval = 250 * time.Millisecond

// kill ends the program (TERM-CLOSE-001): SIGHUP to its process group at
// once, SIGKILL after killGrace if it is still there. It never blocks, so it
// may be called with s.mu held; wait on reaped() after unlocking.
func (t *termBlock) kill() {
	if t != nil && t.ui != nil {
		t.ui.stop()
		return
	}
	if t == nil || t.cmd == nil || t.cmd.Process == nil {
		return
	}
	t.killOnce.Do(func() {
		// The block is going away: its rex.data.terminal.v1 connections
		// end now, and no new one registers while the engine closes
		// (DATA-TERM-007).
		t.endRexStreams(closeBlockClosed, reasonBlockClosed)
		t.endProgram()
		t.closePTY()
		go t.vt.Close()
	})
}

func (t *termBlock) closePTY() {
	t.closeOnce.Do(func() {
		t.fdMu.Lock()
		defer t.fdMu.Unlock()
		t.fdClosed = true
		if t.ptmx != nil {
			_ = t.ptmx.Close()
		}
		t.closeTTY()
	})
}

// reaped is closed once the process has exited and been waited for.
func (t *termBlock) reaped() <-chan struct{} {
	if t == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return t.procDone
}

// waitReaped waits, without s.mu, for killed blocks' processes to be gone,
// so that a close request replies after its programs ended (TERM-CLOSE-001).
func waitReaped(terms []*termBlock) {
	deadline := time.After(reapWait)
	for _, t := range terms {
		select {
		case <-t.reaped():
		case <-deadline:
			return
		}
	}
}

func termsOf(blocks []*Block) []*termBlock {
	out := make([]*termBlock, 0, len(blocks))
	for _, b := range blocks {
		if b.term != nil {
			out = append(out, b.term)
		}
	}
	return out
}

// resize implements TERM-RESIZE-001: emulator first, then the PTY.
// Emulator grid limits. The PTY takes any size from 1 to 65535, as the
// reference does, but the emulator allocates its whole grid, so it is
// clamped (TERM-RESIZE-002, DEV-007).
const (
	maxGridCols = 1000
	maxGridRows = 500
)

func (t *termBlock) resize(cols, rows int) { t.resizeThen(cols, rows, nil) }

// resizeThen is resize, calling between (if not nil) after the emulator
// and before the PTY, so that it comes before the program's SIGWINCH.
func (t *termBlock) resizeThen(cols, rows int, between func()) {
	if cols <= 0 || rows <= 0 || cols > 65535 || rows > 65535 {
		return
	}
	t.reqCols.Store(int32(cols))
	t.reqRows.Store(int32(rows))
	cw, ch := t.cellSize()
	t.vt.SetCellSize(cw, ch)
	t.vt.Resize(min(cols, maxGridCols), min(rows, maxGridRows))
	if t.ui != nil {
		if x := t.block.external; x != nil {
			x.streamMu.Lock()
			st := x.stream
			x.streamMu.Unlock()
			if st != nil {
				_ = st.Resize(cols, rows, cw, ch)
			}
		} else {
			defer t.ui.redraw()
		}
	}
	if between != nil {
		between()
	}
	if t.ptmx != nil {
		t.fdMu.RLock()
		if !t.fdClosed {
			_ = resizePTY(t.ptmx, winsize(cols, rows, cw, ch))
		}
		t.fdMu.RUnlock()
	}
}

// winsize is the PTY's size: the grid, and the text area in pixels from the
// cell size (TERM-RESIZE-001).
func winsize(cols, rows, cw, ch int) *pty.Winsize {
	px := func(n, c int) uint16 { return uint16(min(n*c, 65535)) }
	return &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows), X: px(cols, cw), Y: px(rows, ch)}
}

// foreground returns the PTY's foreground process group, or 0 once closed.
func (t *termBlock) foreground() int {
	t.fdMu.RLock()
	defer t.fdMu.RUnlock()
	if t.fdClosed || t.ptmx == nil {
		return 0
	}
	return foregroundPgrp(t.ptmx)
}

// size is the terminal's size as programs see it.
func (t *termBlock) size() (int, int) {
	if c, r := t.reqCols.Load(), t.reqRows.Load(); c > 0 && r > 0 {
		return int(c), int(r)
	}
	return t.vt.Size()
}

// Prefer a single executable for programs that do not accept arguments
// in BROWSER. Release archives ship nemo-open beside the server. A lone
// binary can make an alias in the private runtime directory.
func (s *Server) browserProgram() string {
	exe, err := os.Executable()
	if err != nil {
		return "nemo-open"
	}
	if path, err := exec.LookPath("nemo-open"); err == nil && sameExecutable(path, exe) {
		return "nemo-open"
	}
	for _, dir := range []string{filepath.Dir(exe), s.cfg.RuntimeDir} {
		if dir == "" {
			continue
		}
		alias := filepath.Join(dir, "nemo-open")
		if dir == s.cfg.RuntimeDir && dir != filepath.Dir(exe) {
			if info, e := os.Stat(dir); e == nil && info.IsDir() && info.Mode().Perm()&0077 == 0 {
				_ = os.Symlink(exe, alias)
			}
		}
		if sameExecutable(alias, exe) {
			return alias
		}
	}
	return "nemo open"
}
func sameExecutable(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}
