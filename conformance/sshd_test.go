// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

// The sshd command gives a scenario a machine to reach over ssh: a private
// sshd on 127.0.0.1, run as the user, that every host name leads to.
//
// Nothing of the user's reaches it. Every command it runs gets an empty
// environment with a PATH holding only the far side's programs, nemo and
// rex, both the server under test behind a wrapper that gives it its own
// HOME, runtime and state directories. The user's shell, its profile and
// its PATH, and with them the user's own servers, stay out of reach.

var (
	sshdOnce sync.Once
	sshdOK   bool
)

func sshdPaths() (sshd, keygen, ssh string) {
	sshd = "/usr/sbin/sshd"
	keygen, _ = exec.LookPath("ssh-keygen")
	ssh, _ = exec.LookPath("ssh")
	return
}

// haveSSHD reports whether a private sshd can run here: [sshd].
func haveSSHD() bool {
	sshdOnce.Do(func() {
		sshd, keygen, ssh := sshdPaths()
		if _, err := os.Stat(sshd); err != nil || keygen == "" || ssh == "" {
			return
		}
		dir, err := os.MkdirTemp("/tmp", "nssh-")
		if err != nil {
			return
		}
		defer os.RemoveAll(dir)
		f, err := newSSHD(dir, sshd, keygen, "/bin/true")
		if err != nil {
			return
		}
		f.stop()
		sshdOK = true
	})
	return sshdOK
}

type sshdFixture struct {
	cmd  *exec.Cmd
	port int
}

func (f *sshdFixture) stop() {
	_ = f.cmd.Process.Kill()
	_ = f.cmd.Wait()
}

// newSSHD starts sshd on a free port with throwaway keys under dir; every
// session runs force.
func newSSHD(dir, sshd, keygen, force string) (*sshdFixture, error) {
	for _, k := range []string{"hostkey", "userkey"} {
		if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, k)).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("ssh-keygen: %v: %s", err, out)
		}
	}
	pub, err := os.ReadFile(filepath.Join(dir, "userkey.pub"))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "authorized_keys"), pub, 0o600); err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cfg := fmt.Sprintf(`ListenAddress 127.0.0.1
Port %d
HostKey %s/hostkey
AuthorizedKeysFile %s/authorized_keys
PasswordAuthentication no
KbdInteractiveAuthentication no
UsePAM no
StrictModes no
PidFile %s/sshd.pid
AllowStreamLocalForwarding yes
ForceCommand %s
`, port, dir, dir, dir, force)
	if err := os.WriteFile(filepath.Join(dir, "sshd_config"), []byte(cfg), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(sshd, "-D", "-e", "-f", filepath.Join(dir, "sshd_config"))
	logf, err := os.Create(filepath.Join(dir, "sshd.log"))
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	f := &sshdFixture{cmd: cmd, port: port}
	for deadline := time.Now().Add(5 * time.Second); ; {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			return f, nil
		}
		if time.Now().After(deadline) {
			f.stop()
			log, _ := os.ReadFile(filepath.Join(dir, "sshd.log"))
			return nil, fmt.Errorf("sshd did not start: %s", log)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// sshdCmd: sshd starts the far machine for this scenario. It sets SSHUSER
// to the user to log in as, puts an ssh on PATH that goes to it, and gives
// the CLI a short runtime directory for its forwards. With autostart=0 the
// far side's commands run with NEMO_AUTOSTART and REX_AUTOSTART set to 0.
func sshdCmd(serverBin string) func(ts *testscript.TestScript, neg bool, args []string) {
	return func(ts *testscript.TestScript, neg bool, args []string) {
		autostart := ""
		pipe := false
		for _, a := range args {
			if a == "stdio" {
				pipe = true
			} else if a == "autostart=0" {
				autostart = "NEMO_AUTOSTART=0 REX_AUTOSTART=0 "
			} else {
				ts.Fatalf("usage: sshd [autostart=0] [stdio]")
			}
		}
		sshd, keygen, ssh := sshdPaths()
		// The far side's PATH holds the wrappers, so a bare name would
		// lead back to them.
		serverBin, err := exec.LookPath(serverBin)
		ts.Check(err)
		serverBin, err = filepath.Abs(serverBin)
		ts.Check(err)
		dir, err := os.MkdirTemp("/tmp", "nssh-")
		ts.Check(err)
		ts.Defer(func() { os.RemoveAll(dir) })
		far := filepath.Join(dir, "far")
		bin := filepath.Join(dir, "bin")
		local := filepath.Join(dir, "local")
		for _, d := range []string{far, filepath.Join(far, "home"), filepath.Join(far, "run"), bin, local} {
			ts.Check(os.MkdirAll(d, 0o700))
		}
		farEnv := fmt.Sprintf("HOME=%s/home REX_RUNTIME_DIR=%s/run NEMO_RUNTIME_DIR=%s/run NEMO_STATE_DIR=%s/state", far, far, far, far)
		wrapper := fmt.Sprintf("#!/bin/sh\nexec /usr/bin/env -u NEMO_SERVER -u REX_SERVER %s %q \"$@\"\n", farEnv, serverBin)
		for _, name := range []string{"nemo", "rex"} {
			ts.Check(os.WriteFile(filepath.Join(far, name), []byte(wrapper), 0o700))
		}
		force := filepath.Join(dir, "force.sh")
		// Every far command, not only the wrappers, uses the far runtime and
		// state directories, so that cleanup finds any server started there.
		ts.Check(os.WriteFile(force, []byte(fmt.Sprintf("#!/bin/sh\nexec /usr/bin/env -i %sPATH=%s:/usr/bin:/bin %s LANG=C /bin/sh -c \"$SSH_ORIGINAL_COMMAND\"\n", autostart, far, farEnv)), 0o700))
		if pipe {
			// A real SSH connection, with the two startup verbs available
			// on a host without a POSIX login shell. Record the stream calls.
			body := fmt.Sprintf(`#!/bin/sh
case "$SSH_ORIGINAL_COMMAND" in
  sh\ *) echo "'sh' is not recognized as an internal or external command" >&2; exit 1 ;;
  'nemo __internal autostart-status'|'rex __internal autostart-status') verb=autostart-status ;;
  'nemo __internal dial-stdio'|'rex __internal dial-stdio') verb=dial-stdio ;;
  *) exit 127 ;;
esac
echo "$verb" >>%s/used
exec /usr/bin/env -i %sPATH=%s:/usr/bin:/bin %s LANG=C %s/nemo __internal "$verb"
`, far, autostart, far, farEnv, far)
			ts.Check(os.WriteFile(force, []byte(body), 0o700))
		}
		f, err := newSSHD(dir, sshd, keygen, force)
		ts.Check(err)
		ts.Defer(func() {
			// A server the far side started outlives the ssh session.
			stopLeftover(filepath.Join(far, "nemo"), filepath.Join(far, "run"), []string{"PATH=/usr/bin:/bin"})
			f.stop()
		})
		sshCfg := fmt.Sprintf(`Host *
  HostName 127.0.0.1
  Port %d
  IdentityFile %s/userkey
  IdentitiesOnly yes
  StrictHostKeyChecking no
  UserKnownHostsFile %s/known_hosts
  LogLevel ERROR
`, f.port, dir, dir)
		ts.Check(os.WriteFile(filepath.Join(dir, "ssh_config"), []byte(sshCfg), 0o600))
		ts.Check(os.WriteFile(filepath.Join(bin, "ssh"), []byte(fmt.Sprintf("#!/bin/sh\nexec %q -F %s/ssh_config \"$@\"\n", ssh, dir)), 0o700))
		ts.Setenv("PATH", bin+":"+ts.Getenv("PATH"))
		ts.Setenv("REX_RUNTIME_DIR", local)
		ts.Setenv("NEMO_RUNTIME_DIR", local)
		ts.Setenv("SSHUSER", currentUser())
		ts.Setenv("FARRUN", filepath.Join(far, "run"))
		ts.Setenv("FARBIN", far)
	}
}

func currentUser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	out, _ := exec.Command("id", "-un").Output()
	return strings.TrimSpace(string(out))
}
