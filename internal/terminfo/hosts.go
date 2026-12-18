// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// terminfo host (spec/features/019-remote-hosts, TI-HOST-*): putting the
// entry on another machine, and the list of machines that have it.

// ListedHosts is every line of the hosts file that is not blank or a
// comment, in order, including lines the guard skips (TI-HOST-003).
func (e Env) ListedHosts() []string {
	b, err := os.ReadFile(e.HostsPath())
	if err != nil {
		return nil
	}
	var hosts []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			hosts = append(hosts, l)
		}
	}
	return hosts
}

// CheckHost refuses a spelling ssh could read as more than one host.
func CheckHost(h string) error {
	for _, r := range h {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-_:", r) {
			continue
		}
		return fmt.Errorf("invalid host: %q contains %q, and a host may use only letters, digits, '.', '-', '_' and ':'", h, string(r))
	}
	if h == "" {
		return errors.New("invalid host: it is empty")
	}
	return nil
}

// Record adds host to the hosts file unless it is there already, ignoring
// case; it reports whether it was added. A guard that exists is rewritten
// to match (TI-HOST-002).
func (e Env) Record(host string) (bool, error) {
	if err := CheckHost(host); err != nil {
		return false, err
	}
	for _, h := range e.ListedHosts() {
		if strings.EqualFold(h, host) {
			return false, nil
		}
	}
	old, err := os.ReadFile(e.HostsPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		old = append(old, '\n')
	}
	return true, e.writeHosts(append(old, host+"\n"...))
}

// Forget takes host out of the hosts file, ignoring case; it reports
// whether it was there. Comments and other lines are kept.
func (e Env) Forget(host string) (bool, error) {
	if err := CheckHost(host); err != nil {
		return false, err
	}
	old, err := os.ReadFile(e.HostsPath())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var keep []string
	found := false
	lines := strings.SplitAfter(string(old), "\n")
	for _, l := range lines {
		if strings.EqualFold(strings.TrimSpace(l), host) {
			found = true
			continue
		}
		keep = append(keep, l)
	}
	if !found {
		return false, nil
	}
	return true, e.writeHosts([]byte(strings.Join(keep, "")))
}

func (e Env) writeHosts(b []byte) error {
	if err := os.MkdirAll(filepath.Dir(e.HostsPath()), 0o755); err != nil {
		return err
	}
	if err := writeAtomic(e.HostsPath(), b, 0o600); err != nil {
		return err
	}
	if _, err := os.Stat(e.GuardPath()); err == nil {
		_, err = writeGuard(e, false)
		return err
	}
	return nil
}

// HasGuard reports whether this account has nemo's guard file.
func (e Env) HasGuard() bool {
	_, err := os.Stat(e.GuardPath())
	return err == nil
}

// installMark is what the far side prints once tic has succeeded.
const installMark = "nemo-terminfo-installed"

// installScript compiles the entry read from standard input into the far
// account's ~/.terminfo, showing tic's complaints only when it fails.
const installScript = `sh -c 'mkdir -p "$HOME/.terminfo" || exit; ` +
	`msg=$(tic -x -o "$HOME/.terminfo" - 2>&1) || { rc=$?; printf "%s\n" "$msg" >&2; exit $rc; }; ` +
	`echo ` + installMark + `'`

// InstallRemote compiles the entry on dest over ssh (TI-HOST-001). ssh's
// own messages, and any prompt it makes on the terminal, go to stderr.
func (e Env) InstallRemote(dest string, sshOpts []string, stderr io.Writer) error {
	ssh := e.lookPath("ssh")
	if ssh == "" {
		return errors.New("no ssh program is on PATH")
	}
	args := append([]string{"-T", "-o", "ControlMaster=no", "-o", "ControlPath=none"}, sshOpts...)
	args = append(args, "--", dest, installScript)
	cmd := exec.Command(ssh, args...)
	cmd.Env = e.environ("HOME="+e.Home, "PATH="+e.Path, "TERM="+Fallback)
	cmd.Stdin = strings.NewReader(source)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ssh %s: %w", dest, err)
	}
	if !strings.Contains(out.String(), installMark) {
		return fmt.Errorf("ssh %s: the far side never said the entry was compiled; does a forced command replace the one nemo sent?", dest)
	}
	return nil
}

// Resolved runs `ssh -G` for dest as a pane with TERM=xterm-rex would,
// returning the host name ssh would connect to and whether it would
// announce xterm-256color.
func (e Env) Resolved(dest string, sshOpts []string) (hostname string, downgraded bool, err error) {
	args := append(append([]string{"-G"}, sshOpts...), "--", dest)
	out, _, err := e.run(SSHTimeout, e.lookPath("ssh"), args, "TERM="+Name)
	if errors.Is(err, errTimedOut) {
		return "", false, errors.New("ssh -G did not answer within " + SSHTimeout.String())
	}
	if err != nil {
		return "", false, fmt.Errorf("ssh -G %s: %w", dest, err)
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && strings.EqualFold(f[0], "hostname") {
			hostname = f[1]
		}
	}
	return hostname, downgrades(out), nil
}

// DestHost is the host part of an ssh destination: [ssh://][user@]host[:port].
func DestHost(dest string) string {
	h := dest
	uri := strings.HasPrefix(h, "ssh://")
	h = strings.TrimPrefix(h, "ssh://")
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	if uri {
		if strings.HasPrefix(h, "[") {
			if i := strings.Index(h, "]"); i > 0 {
				return h[1:i]
			}
		}
		if i := strings.LastIndex(h, ":"); i >= 0 && strings.Count(h, ":") == 1 {
			h = h[:i]
		}
	}
	return h
}
