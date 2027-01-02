// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// An ssh:// endpoint reaches a server on another machine through the
// system's ssh (SSH-ADDR-001): one ssh run asks the far side for its
// server's socket, starting that server when allowed (SSH-FIND-001), and a
// second keeps a local socket forwarded to it for as long as the connection
// lasts (SSH-FWD-001).

// SSHError is a failure of the ssh transport, before any server answered.
type SSHError struct{ Msg string }

func (e *SSHError) Error() string { return e.Msg }

// sshCommand is the ssh program; tests point it elsewhere.
var sshCommand = "ssh"

// remotePrograms are tried in order on the far side (SSH-FIND-002): nemo,
// then the reference's CLI, each on PATH and where an unprivileged install
// puts it.
var remotePrograms = []string{
	"nemo", "$HOME/.local/bin/nemo",
	"rex", "$HOME/.local/bin/rex",
	"$HOME/Library/Application Support/com.superlogical.rex/RexServer/Versions/Current/Rex Server.app/Contents/MacOS/rex",
}

// findScript prints the far server's status as JSON, starting the server
// unless autostart is turned off there; it exits 127 when no program is
// found.
func findScript() string {
	return programScript(`case "${NEMO_AUTOSTART-${REX_AUTOSTART-}}" in ""|1|t|T|true|TRUE|True) GODEBUG= exec "$p" server start --json;; ` +
		`*) GODEBUG= exec "$p" server status --json;; esac`)
}

func programScript(action string) string {
	var b strings.Builder
	b.WriteString("for p in")
	for _, p := range remotePrograms {
		b.WriteString(` "` + p + `"`)
	}
	b.WriteString(`; do if command -v "$p" >/dev/null 2>&1; then ` + action + `; fi; done; exit 127`)
	return b.String()
}

// shellQuote makes s one word for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parseSSH reads ssh://[USER@]HOST[:PORT][/SOCKET].
func parseSSH(s string) (Endpoint, error) {
	u, err := url.Parse(s)
	if err != nil {
		return Endpoint{}, fmt.Errorf("bad endpoint %q: %w", s, err)
	}
	if u.Host == "" || u.Hostname() == "" {
		return Endpoint{}, fmt.Errorf("bad endpoint %q: no host", s)
	}
	if _, has := u.User.Password(); has {
		return Endpoint{}, fmt.Errorf("bad endpoint %q: a password does not belong in the address; ssh asks for it, or uses your keys", s)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return Endpoint{}, fmt.Errorf("bad endpoint %q: no query or fragment is allowed", s)
	}
	dest := "ssh://"
	if u.User != nil {
		dest += u.User.Username() + "@"
	}
	dest += u.Host
	ep := Endpoint{Network: "ssh", Address: dest}
	if u.Path != "" && u.Path != "/" {
		ep.Socket = u.Path
	}
	return ep, nil
}

// sshName is USER@HOST as messages show it.
func (e Endpoint) sshName() string {
	return strings.TrimPrefix(e.Address, "ssh://")
}

var forwardSeq atomic.Int64

// sshDir is where local forward sockets go.
func (e Endpoint) sshDir() string {
	if e.SSHDir != "" {
		return e.SSHDir
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("nemo-ssh-%d", os.Getuid()))
}

// tunnel is one running forward.
type tunnel struct {
	local      string
	remote     string // the far socket
	stdin      io.Closer
	proc       *os.Process
	exited     chan struct{} // closed once ssh has been reaped
	once       sync.Once
	closeStdio context.CancelFunc
}

func (t *tunnel) stop() {
	t.once.Do(func() {
		if t.closeStdio != nil {
			t.closeStdio()
			return
		}
		_ = t.stdin.Close()
		_ = t.proc.Kill()
		<-t.exited
		_ = os.Remove(t.local)
	})
}

// openSSH starts a forward to the far server. Unless refind is set, a
// socket path remembered from an earlier connection is used; cached says
// so, and a caller that gets no answer through it asks again with refind
// (SSH-FIND-003).
func openSSH(ctx context.Context, ep Endpoint, refind bool) (t *tunnel, local Endpoint, cached bool, err error) {
	remote := ep.Socket
	if runtime.GOOS == "windows" && remote != "" {
		return nil, Endpoint{}, false, &SSHError{Msg: "an explicit remote Unix socket cannot be forwarded from Windows"}
	}
	if remote == "" && !refind && runtime.GOOS != "windows" {
		remote = cacheGet(ep.SSHCache, ep.Address)
		cached = remote != ""
	}
	if remote == "" {
		location, err := findRemote(ctx, ep)
		if err != nil {
			return nil, Endpoint{}, false, err
		}
		if location.program != "" {
			active, cancel := context.WithCancel(context.Background())
			ep.stdio = &stdioRoute{lifetime: active, program: location.program}
			return &tunnel{closeStdio: cancel, remote: ep.Address}, ep, false, nil
		}
		remote = location.socket
		cachePut(ep.SSHCache, ep.Address, remote)
	}
	if t, err = forward(ctx, ep, remote); err != nil {
		return nil, Endpoint{}, false, err
	}
	return t, Endpoint{Network: "unix", Address: t.local}, cached, nil
}

// Either a Unix socket to forward or a fixed program selected here.
// Never use the server's status response as an SSH command or argument.
type remoteLocation struct{ socket, program string }

var errNoProgram = errors.New("remote command unavailable")

func sshSession(ctx context.Context, address string, words ...string) *exec.Cmd {
	args := []string{"-T", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=5", "-o", "BatchMode=yes",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", "--", address}
	cmd := exec.CommandContext(ctx, sshCommand, append(args, words...)...)
	detachSSH(cmd)
	return cmd
}

// The default Windows login shell normally reports a missing command
// with exit code 1. Do not retry an actual server error with another CLI.
func missingCommand(code int, stderr, name string) bool {
	s := strings.ToLower(strings.TrimSpace(stderr))
	if code == 127 || code == 9009 {
		return true
	}
	if code != 1 {
		return false
	}
	return strings.HasPrefix(s, "'"+name+"'") || strings.HasPrefix(s, "\""+name+"\"") ||
		strings.HasPrefix(s, name+" :") || strings.HasPrefix(s, name+":") ||
		strings.Contains(s, "commandnotfoundexception")
}

func findRemote(ctx context.Context, ep Endpoint) (remoteLocation, error) {
	// With a Windows client, try commands that also work without a
	// POSIX shell. Otherwise preserve ordinary Unix socket forwarding.
	if runtime.GOOS != "windows" {
		if result, err := probeRemote(ctx, ep, "sh"); !errors.Is(err, errNoProgram) {
			return result, err
		}
	}
	for _, program := range []string{"nemo", "rex"} {
		if result, err := probeRemote(ctx, ep, program); !errors.Is(err, errNoProgram) {
			return result, err
		}
	}
	if runtime.GOOS == "windows" {
		if result, err := probeRemote(ctx, ep, "sh"); !errors.Is(err, errNoProgram) {
			return result, err
		}
	}
	return remoteLocation{}, &SSHError{Msg: fmt.Sprintf("neither nemo nor rex was found on %s: install one there, on the PATH that ssh gives commands (~/.local/bin is also tried)", ep.sshName())}
}

func probeRemote(ctx context.Context, ep Endpoint, program string) (remoteLocation, error) {
	args := []string{program, "__internal", "autostart-status"}
	if program == "sh" {
		args = []string{"sh", "-c", shellQuote(findScript())}
	}
	cmd := sshSession(ctx, ep.Address, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return remoteLocation{}, ctx.Err()
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ee.ExitCode() == 255 {
				return remoteLocation{}, &SSHError{Msg: fmt.Sprintf("ssh could not connect to %s: %s", ep.sshName(), lastLine(stderr.String(), err))}
			}
			if missingCommand(ee.ExitCode(), stderr.String(), program) {
				return remoteLocation{}, errNoProgram
			}
		}
		return remoteLocation{}, &SSHError{Msg: fmt.Sprintf("no server is running on %s, and none was started: %s", ep.sshName(), lastLine(stderr.String(), err))}
	}
	var st struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &st); err != nil || st.Endpoint == "" {
		return remoteLocation{}, &SSHError{Msg: fmt.Sprintf("the server on %s did not say where it listens: %s", ep.sshName(), truncate(stdout.Bytes()))}
	}
	far, err := ParseEndpoint(st.Endpoint)
	if err != nil || far.Network != "unix" && far.Network != "npipe" {
		return remoteLocation{}, &SSHError{Msg: fmt.Sprintf("the server on %s did not report a local socket or named pipe", ep.sshName())}
	}
	if runtime.GOOS == "windows" || far.Network == "npipe" || program != "sh" {
		return remoteLocation{program: program}, nil
	}
	return remoteLocation{socket: far.Address}, nil
}

// forward starts ssh -L LOCAL:REMOTE and waits for LOCAL to accept
// (SSH-FWD-001). Instead of -N, ssh runs a far command that reads its
// input until the end: that input is a pipe from this process, so when the
// process ends, however it ends, the far command and the forward end too.
func forward(ctx context.Context, ep Endpoint, remote string) (*tunnel, error) {
	dir := ep.sshDir()
	if err := privateDir(dir); err != nil {
		return nil, &SSHError{Msg: err.Error()}
	}
	sum := sha256.Sum256([]byte(ep.Address + "\x00" + remote))
	local := filepath.Join(dir, fmt.Sprintf("%s-%d-%d.sock", hex.EncodeToString(sum[:4]), os.Getpid(), forwardSeq.Add(1)))
	if err := CheckSocketPath(local); err != nil {
		return nil, err
	}
	cmd := exec.Command(sshCommand, "-T",
		"-o", "ExitOnForwardFailure=yes", "-o", "StreamLocalBindUnlink=yes", "-o", "StreamLocalBindMask=0177",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=5",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "BatchMode=yes",
		"-L", local+":"+remote, "--", ep.Address, "cat >/dev/null")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	detachSSH(cmd)
	if err := cmd.Start(); err != nil {
		return nil, &SSHError{Msg: fmt.Sprintf("running ssh: %v", err)}
	}
	t := &tunnel{local: local, remote: remote, stdin: stdin, proc: cmd.Process, exited: make(chan struct{})}
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		_ = os.Remove(local)
		close(t.exited)
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if c, err := net.Dial("unix", local); err == nil {
			c.Close()
			return t, nil
		}
		select {
		case <-t.exited:
			return nil, &SSHError{Msg: fmt.Sprintf("the ssh forward to %s ended: %s", ep.sshName(), lastLine(stderr.String(), waitErr))}
		case <-ctx.Done():
			t.stop()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// lastLine is the last non-empty line ssh wrote, else the exit error.
func lastLine(s string, err error) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}

// ---- the socket cache (SSH-FIND-003) ---------------------------------------

type sshCache struct {
	Sockets map[string]string `json:"ssh_sockets"`
}

var cacheMu sync.Mutex

func cacheGet(file, dest string) string {
	if file == "" {
		return ""
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	var c sshCache
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c.Sockets[dest]
}

func cachePut(file, dest, socket string) {
	if file == "" {
		return
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	var c sshCache
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Sockets == nil {
		c.Sockets = map[string]string{}
	}
	if socket == "" {
		delete(c.Sockets, dest)
	} else {
		c.Sockets[dest] = socket
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.%d.tmp", file, os.Getpid())
	if os.WriteFile(tmp, append(b, '\n'), 0o600) == nil {
		_ = os.Rename(tmp, file)
	}
}
