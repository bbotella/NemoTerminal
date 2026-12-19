// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Guard states reported by status (TI-STATUS-002).
const (
	GuardActive   = "active"        // hosts lacking the entry are told xterm-256color
	GuardAbsent   = "absent"        // ssh would pass the name on unchanged
	GuardNoClient = "no-ssh-client" // PATH has no ssh program
)

// probeHost is the destination given to `ssh -G`. The .invalid top-level
// domain never resolves, and -G never connects anyway.
const probeHost = "nemo-guard-probe.invalid"

// SSHState is what nemo learned from the ssh client (TI-GUARD-003).
type SSHState struct {
	Client   string // path of ssh, or "" when none is on PATH
	Version  string // first line of `ssh -V`
	SetEnvOK bool   // the client understands SetEnv (OpenSSH 7.8 or later)
	Guard    string // GuardActive, GuardAbsent or GuardNoClient
	Detail   string // why the guard is absent, when it is
	// WorksAlone reports whether nemo's guard file, read on its own,
	// downgrades the name; it tells "something earlier wins" apart from
	// "the guard is wrong".
	WorksAlone bool
	// TimedOut is set when ssh -V or ssh -G took longer than SSHTimeout
	// (TI-GUARD-004).
	TimedOut bool
}

// DefaultSSHTimeout bounds each ssh run. ssh -G evaluates the whole ssh
// configuration, including the user's own Match exec commands, and the
// server waits for it at start (TI-GUARD-004).
const DefaultSSHTimeout = 2 * time.Second

// SSHTimeout is the limit in use. Only tests change it, so that a loaded
// machine running real ssh does not make them fail: in process by setting
// it, and in the CLI scenarios, which run nemo as its own process, with
// NEMO_TEST_SSH_TIMEOUT (a Go duration).
var SSHTimeout = sshTimeout(os.Getenv("NEMO_TEST_SSH_TIMEOUT"))

func sshTimeout(s string) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return DefaultSSHTimeout
}

// ticTimeout bounds a tic run.
const ticTimeout = 10 * time.Second

// lookPath finds an executable in the Env's PATH.
func (e Env) lookPath(name string) string {
	for _, d := range filepath.SplitList(e.Path) {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// environ returns the Env's environment with the given variables replaced.
func (e Env) environ(set ...string) []string {
	drop := map[string]bool{}
	for _, kv := range set {
		k, _, _ := strings.Cut(kv, "=")
		drop[k] = true
	}
	var out []string
	for _, kv := range e.Environ {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}

// errTimedOut is returned by run when the command did not finish in time.
var errTimedOut = errors.New("did not answer in time")

func (e Env) run(timeout time.Duration, name string, args []string, set ...string) (stdout, stderr []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// A child that keeps the output open (a Match exec command, say) must
	// not hold the caller past the deadline.
	cmd.WaitDelay = 200 * time.Millisecond
	cmd.Env = e.environ(append([]string{"HOME=" + e.Home, "PATH=" + e.Path}, set...)...)
	cmd.Dir = os.TempDir()
	var o, eb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &eb
	cmd.Stdin = nil
	err = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = errTimedOut
	}
	return o.Bytes(), eb.Bytes(), err
}

var reOpenSSH = regexp.MustCompile(`OpenSSH_(\d+)\.(\d+)`)

// setEnvSupported reports whether an ssh version string is OpenSSH 7.8 or
// later. A client that does not say which version it is gets the benefit
// of the doubt: the -G probe still decides whether the guard works.
func setEnvSupported(version string) bool {
	m := reOpenSSH.FindStringSubmatch(version)
	if m == nil {
		return true
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > 7 || major == 7 && minor >= 8
}

// ProbeSSH asks the ssh client what it would send to a host without the
// entry, from a pane whose TERM is xterm-rex (TI-GUARD-003). Nothing is
// contacted: `ssh -G` only prints the configuration it resolved.
func (e Env) ProbeSSH() SSHState {
	s := SSHState{Client: e.lookPath("ssh"), SetEnvOK: true}
	if s.Client == "" {
		s.Guard = GuardNoClient
		return s
	}
	_, verr, err := e.run(SSHTimeout, s.Client, []string{"-V"})
	if errors.Is(err, errTimedOut) {
		s.Guard, s.Detail, s.TimedOut = GuardAbsent, "ssh -V did not answer within "+SSHTimeout.String(), true
		return s
	}
	s.Version = strings.TrimSpace(firstLine(string(verr)))
	s.SetEnvOK = setEnvSupported(s.Version)
	s.Guard, s.Detail, s.TimedOut = e.probe(nil)
	if s.Guard != GuardActive && !s.TimedOut {
		if b, err := os.ReadFile(e.GuardPath()); err == nil {
			s.WorksAlone = e.guardWorksAlone(b)
		}
	}
	return s
}

// probe runs `ssh -G` (with extra arguments) as a pane with TERM=xterm-rex
// would, and reports whether TERM is replaced by xterm-256color.
func (e Env) probe(extra []string) (state, detail string, timedOut bool) {
	args := append([]string{"-G"}, extra...)
	args = append(args, "--", probeHost)
	out, _, err := e.run(SSHTimeout, e.lookPath("ssh"), args, "TERM="+Name)
	if errors.Is(err, errTimedOut) {
		return GuardAbsent, "ssh -G did not answer within " + SSHTimeout.String(), true
	}
	if err != nil {
		return GuardAbsent, "ssh -G failed: " + err.Error(), false
	}
	if downgrades(out) {
		return GuardActive, "", false
	}
	return GuardAbsent, "ssh -G would pass TERM on unchanged", false
}

// downgrades reports whether `ssh -G` output sets TERM=xterm-256color.
func downgrades(out []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || !strings.EqualFold(f[0], "setenv") {
			continue
		}
		for _, kv := range f[1:] {
			if strings.HasPrefix(kv, "TERM=") {
				return kv == "TERM="+Fallback
			}
		}
	}
	return false
}

// guardWorksAlone feeds a throwaway copy of the guard to `ssh -G -F`, so
// that no other configuration is read.
func (e Env) guardWorksAlone(guard []byte) bool {
	f, err := os.CreateTemp("", "nemo-guard-*.conf")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(guard)
	if cerr := f.Close(); werr != nil || cerr != nil {
		return false
	}
	st, _, _ := e.probe([]string{"-F", f.Name()})
	return st == GuardActive
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// guardMatch is the ssh condition that holds inside a pane using the
// entry. ssh runs it with the local environment, where TERM is the pane's.
const guardMatch = `exec "/bin/sh -c 'test x$TERM = x` + Name + `'"`

// GuardText is the content of nemo's guard file for the recorded hosts
// (TI-GUARD-001).
func (e Env) GuardText(hosts []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `# Generated by "nemo terminfo setup"; nemo replaces this file, so do not edit it.
# "nemo terminfo remove" takes it out of use.
#
# In a pane whose TERM is %s, ssh reports %s instead: a host that
# lacks the %s entry would leave curses programs unable to draw. Hosts listed in
# %s
# keep %s; run "nemo terminfo setup" again after changing that list.
# Outside such a pane the block below matches nothing.

`, Name, Fallback, Name, e.HostsPath(), Name)
	b.WriteString("Match ")
	if len(hosts) > 0 {
		b.WriteString("host ")
		for _, h := range hosts {
			b.WriteString("!" + h + ",")
		}
		b.WriteString("* ")
	}
	b.WriteString(guardMatch + "\n    SetEnv TERM=" + Fallback + "\n")
	return b.String()
}

// Hosts reads the hosts file: one host per line, blank lines and lines
// starting with # ignored, and nothing that ssh would read as more than one
// pattern (TI-GUARD-002).
func (e Env) Hosts() []string {
	b, err := os.ReadFile(e.HostsPath())
	if err != nil {
		return nil
	}
	var hosts []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.ContainsAny(l, " \t,\"!*?") {
			continue
		}
		hosts = append(hosts, l)
	}
	return hosts
}
