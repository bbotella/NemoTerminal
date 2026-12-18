// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// schemePorts are the ports a URL without one goes to (FWD-CLI-OPEN-001).
var schemePorts = map[string]uint16{
	"http": 80, "https": 443, "ssh": 22, "postgres": 5432, "postgresql": 5432,
	"mysql": 3306, "redis": 6379, "vnc": 5900,
}

// fwdTarget is what open or share forwards to: a URL, or host and port.
type fwdTarget struct {
	u    *url.URL // nil for host:port or a port
	host string
	port uint16
}

var errNotTarget = errors.New("not a URL, host:port or port")

// parseTarget reads a URL, host:port or port. errNotTarget means the
// argument is none of them (for open, it may name a block).
func parseTarget(s string) (*fwdTarget, error) {
	bad := func(format string, a ...any) error {
		return exitErr(exitUsage, fmt.Errorf("target %q: %s", s, fmt.Sprintf(format, a...)))
	}
	port := func(p string) (uint16, error) {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return 0, bad("port %q is not a number from 1 to 65535", p)
		}
		return uint16(n), nil
	}
	switch {
	case strings.HasPrefix(s, "block:"):
		return nil, errNotTarget // a block's full ID
	case strings.Contains(s, "://"):
		u, err := url.Parse(s)
		if err != nil {
			return nil, bad("%v", err)
		}
		t := &fwdTarget{u: u, host: u.Hostname()}
		if t.host == "" {
			t.host = "localhost"
		}
		if p := u.Port(); p != "" {
			if t.port, err = port(p); err != nil {
				return nil, err
			}
		} else if t.port = schemePorts[u.Scheme]; t.port == 0 {
			return nil, bad("give a port; nemo does not know the usual port for %s", u.Scheme)
		}
		return t, nil
	case strings.Contains(s, ":"):
		h, p, err := net.SplitHostPort(s)
		if err != nil || h == "" {
			return nil, bad("want a URL, host:port or port")
		}
		n, err := port(p)
		if err != nil {
			return nil, err
		}
		return &fwdTarget{host: h, port: n}, nil
	}
	if n, err := strconv.ParseUint(s, 10, 16); err == nil && n > 0 && strings.Trim(s, "0123456789") == "" {
		return &fwdTarget{host: "localhost", port: uint16(n)}, nil
	}
	return nil, errNotTarget
}

// shown is the target's URL, or host:port, with where the forward listens
// in place of the target's host and port.
func (t *fwdTarget) shown(host, port string, alwaysURL bool) string {
	hp := net.JoinHostPort(host, port)
	if t.u == nil {
		if alwaysURL {
			return (&url.URL{Scheme: "http", Host: hp}).String()
		}
		return hp
	}
	u := *t.u
	u.Host = hp
	return u.String()
}

// listenHost is how a listening address is written for a user to reach:
// localhost for the loopback and wildcard addresses, unless wild says
// what a wildcard should be.
func listenHost(ip, wild string) string {
	a := net.ParseIP(ip)
	switch {
	case a == nil:
		return ip
	case a.IsUnspecified():
		return wild
	case a.Equal(net.IPv4(127, 0, 0, 1)):
		return "localhost"
	}
	return a.String()
}

// fwdListenFlags are the --bind and --port of open and share.
type fwdListenFlags struct {
	bind    string
	port    uint16
	session string
}

func (lf *fwdListenFlags) add(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVarP(&lf.bind, "bind", "b", "127.0.0.1", "listen on `ADDRESS` (* for every interface)")
	f.Uint16VarP(&lf.port, "port", "p", 0, "listen on `PORT` (0 takes any free port)")
	f.StringVarP(&lf.session, "session", "s", "", "make the tunnel block in session `SESSION`")
}

// spec is the forward to t, as -L (remote false) or -R would give it.
func (lf *fwdListenFlags) spec(t *fwdTarget, remote bool) (*fwdSpec, error) {
	bind, label, ok := parseBind(lf.bind)
	if !ok {
		return nil, exitErr(exitUsage, fmt.Errorf("--bind: bind address %q is not an IP address, localhost or *", lf.bind))
	}
	f := &fwdSpec{remote: remote, bind: bind, bindLabel: label, port: lf.port, host: strings.Trim(t.host, "[]"), hostPort: t.port}
	f.typed = f.String()
	return f, nil
}

func newForwardOpenCmd(g *globals) *cobra.Command {
	var lf fwdListenFlags
	var urlOnly bool
	cmd := &cobra.Command{
		Use:   "open [flags] (URL | [host:]port | BLOCK)",
		Short: "Reach something on the server's side from here, and open it",
		Long: `Make one -L forward to a target the server reaches, print its URL as seen from
here, and open it: a shorthand for nemo forward new -L.

Give it a URL (say postgres://db/app or http://localhost:8080/app); or
host:port; or just a port on the server's localhost. Without a scheme it is http; without a
port a URL takes its scheme's usual one, which nemo knows for http, https, ssh,
postgres, mysql, redis and vnc.

A target that is none of these names a terminal block, by ID or label, and
the forward is made to the TCP port its programs listen on, a development server
for instance, as http. When they listen on more than one port, the command
lists them for you to pick from and forwards nothing. Only programs still
attached to the terminal count, so a daemon's ports are not found. A label
that looks like host:port or a port is read as one; use the block's ID.

It listens here at --bind and --port, which are 127.0.0.1 and any free port
unless given. Once it does, the command prints the target's URL with that host and
port in it, then opens the URL unless --url-only is given. For http and https
the commands in $BROWSER are tried in turn (separated by colons, %s standing
for the URL, which is appended when there is no %s); otherwise, or when none
of them is installed, the system's handler for the scheme opens it. Since the
browser asks for localhost, sites that check the host name or present a
certificate for their own may not work.

The tunnel block goes in the session --session names, or the default one; for
a terminal it goes where the terminal is, --session then saying which session
to find the terminal in. Like nemo forward new, the command keeps running until
interrupted or until its forward is closed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] == "" {
				return exitErr(exitUsage, errors.New("target must not be empty"))
			}
			g.clientLabel = hostLabel()
			session := lf.session
			t, err := parseTarget(args[0])
			if errors.Is(err, errNotTarget) {
				t, session, err = terminalTarget(cmd.Context(), g, lf.session, args[0])
			}
			if err != nil {
				return err
			}
			f, err := lf.spec(t, false)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			return runForwards(cmd.Context(), g, session, []*fwdSpec{f}, func(fw *forwarder, addr string) {
				h, p, _ := net.SplitHostPort(addr)
				shown := t.shown(listenHost(h, "localhost"), p, true)
				fmt.Fprintln(out, shown)
				if urlOnly {
					return
				}
				go func() {
					if err := openURL(shown); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not open %s: %v\n", shown, err)
					}
				}()
			})
		},
	}
	lf.add(cmd)
	cmd.Flags().BoolVar(&urlOnly, "url-only", false, "print the URL and do not open it")
	return cmd
}

// terminalTarget finds the one TCP port the programs of a terminal block
// listen on (FWD-CLI-OPEN-002). It returns the session to keep the
// forward in: the terminal's.
func terminalTarget(ctx context.Context, g *globals, session, ref string) (*fwdTarget, string, error) {
	ctx, cancel := g.ctx(ctx)
	defer cancel()
	c, err := g.dial(ctx, true)
	if err != nil {
		return nil, "", err
	}
	defer c.Close()
	scope := ""
	if session != "" {
		if scope, err = resolveSession(ctx, c, session); err != nil {
			return nil, "", err
		}
	}
	r, err := resolve(ctx, c, []string{"block"}, ref, scope)
	if err != nil {
		return nil, "", err
	}
	if r.Status != "resolved" {
		return nil, "", r.failure("block")
	}
	sid, bid := r.Target.SessionID, r.Target.BlockID
	if err := attach(ctx, c, sid); err != nil {
		return nil, "", err
	}
	var d struct {
		Block struct {
			Creator string `json:"creator_name"`
			Flavor  string `json:"flavor"`
		} `json:"block"`
	}
	if err := c.Call(ctx, "session.describe_block", map[string]any{"session_id": sid, "block_id": bid}, &d); err != nil {
		return nil, "", err
	}
	if d.Block.Creator != "com.superlogical.terminal" {
		return nil, "", fmt.Errorf("block %q is %s, not a terminal, so it has no ports to forward", ref, d.Block.Flavor)
	}
	var ports struct {
		Status string `json:"status"`
		Ports  []struct {
			Port     uint16 `json:"port"`
			Address  string `json:"address"`
			Protocol string `json:"protocol"`
			PID      int    `json:"pid"`
		} `json:"ports"`
		Processes []struct {
			PID    int    `json:"pid"`
			Name   string `json:"name"`
			Path   string `json:"path"`
			Argv0  string `json:"argv0"`
			Script string `json:"script"`
		} `json:"processes"`
	}
	if err := c.Call(ctx, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "ports", "args": map[string]any{}}, &ports); err != nil {
		return nil, "", err
	}
	if ports.Status != "ok" {
		return nil, "", fmt.Errorf("the server cannot tell which ports the programs in block %q listen on (%s)", ref, ports.Status)
	}
	type found struct {
		addr string
		prog string
	}
	var tcp []found
	for _, p := range ports.Ports {
		if p.Protocol != "tcp" {
			continue
		}
		// A program listening everywhere is reached on the loopback.
		host := p.Address
		switch host {
		case "0.0.0.0":
			host = "127.0.0.1"
		case "::":
			host = "::1"
		}
		prog := ""
		for _, pr := range ports.Processes {
			if pr.PID == p.PID {
				switch {
				case pr.Script != "":
					prog = filepath.Base(pr.Script)
				case pr.Argv0 != "":
					prog = pr.Argv0
				case pr.Path != "":
					prog = pr.Path
				default:
					prog = pr.Name
				}
			}
		}
		tcp = append(tcp, found{net.JoinHostPort(host, strconv.Itoa(int(p.Port))), prog})
	}
	switch len(tcp) {
	case 0:
		return nil, "", fmt.Errorf("no program in block %q is listening on a TCP port", ref)
	case 1:
		h, p, _ := net.SplitHostPort(tcp[0].addr)
		n, _ := strconv.ParseUint(p, 10, 16)
		return &fwdTarget{host: h, port: uint16(n)}, sid, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "the programs in block %q listen on %d ports; forward one with:", ref, len(tcp))
	for _, f := range tcp {
		fmt.Fprintf(&b, "\n  nemo forward open %s  (%s)", f.addr, f.prog)
	}
	return nil, "", errors.New(b.String())
}

// openURL opens u: with $BROWSER for http and https, else, or when no
// command there is installed, with the system's handler.
func openURL(u string) error {
	scheme, _, _ := strings.Cut(u, ":")
	if b := os.Getenv("BROWSER"); b != "" && (scheme == "http" || scheme == "https") {
		for _, line := range strings.Split(b, ":") {
			f := strings.Fields(line)
			if len(f) == 0 {
				continue
			}
			if _, err := exec.LookPath(f[0]); err != nil {
				continue
			}
			args, subst := f[1:], false
			for i, a := range args {
				if strings.Contains(a, "%s") {
					args[i], subst = strings.ReplaceAll(a, "%s", u), true
				}
			}
			if !subst {
				args = append(args, u)
			}
			if err := exec.Command(f[0], args...).Run(); err != nil {
				return fmt.Errorf("%s: %w", f[0], err)
			}
			return nil
		}
	}
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", u)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		c = exec.Command("xdg-open", u)
	}
	return c.Run()
}

func newForwardShareCmd(g *globals) *cobra.Command {
	var lf fwdListenFlags
	cmd := &cobra.Command{
		Use:   "share [flags] (URL | [host:]port)",
		Short: "Let the server's side reach something on this machine",
		Long: `Make one -R forward to a target this machine reaches, and print where the
server listens for it: a shorthand for nemo forward new -R.

Give it a URL (say http://127.0.0.1:3000/); or host:port; or just a port
on this machine's localhost; a URL without a port is read as nemo forward open reads
it.

The server listens on --bind and --port (127.0.0.1 and any free port unless
given); --bind '*' lets other machines in. Once it listens, the command prints
the target's URL with the server's host and port in it, or host:port for a
target that is not a URL. With a wildcard bind address, that host is the one
nemo reached the server at. Those who connect ask for the server, not the target, so sites
that check the host name or present a certificate for their own may not work.

The tunnel block goes in the session --session names, or the default one.
Like nemo forward new, the command keeps running until interrupted or until
its forward is closed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := parseTarget(args[0])
			if errors.Is(err, errNotTarget) {
				return exitErr(exitUsage, fmt.Errorf("target %q: want a URL, host:port or port", args[0]))
			}
			if err != nil {
				return err
			}
			g.clientLabel = hostLabel()
			f, err := lf.spec(t, true)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			return runForwards(cmd.Context(), g, lf.session, []*fwdSpec{f}, func(fw *forwarder, addr string) {
				h, p, _ := net.SplitHostPort(addr)
				c, _ := fw.conn()
				fmt.Fprintln(out, t.shown(listenHost(h, serverHost(c.Origin().Network, c.Origin().Address)), p, false))
			})
		},
	}
	lf.add(cmd)
	return cmd
}

// serverHost is the host a server was reached at: localhost for a socket,
// the host of an ssh:// address.
func serverHost(network, address string) string {
	if network != "ssh" {
		return "localhost"
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return "localhost"
	}
	return u.Hostname()
}
