// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package cli is the nemo command line. Commands follow the reference CLI's
// grammar and send the same requests (spec/features/005..008).
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/spf13/cobra"
)

// Exit codes (CLI reference): 1 failure, 2 usage, 3 target not found,
// 4 server unreachable, 130 interrupted.
const (
	exitFailure     = 1
	exitUsage       = 2
	exitTarget      = 3
	exitUnreachable = 4
)

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func exitErr(code int, err error) error { return &exitError{code, err} }

// silentExit ends the program with a code and no message.
type silentExit int

func (e silentExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

type unreachable struct{ err error }

func (u *unreachable) Error() string { return u.err.Error() }
func (u *unreachable) Unwrap() error { return u.err }

type globals struct {
	// clientLabel, when set, labels the client in its hello; forward new
	// sets the short host name, as the reference does, so that a later run
	// can tell its own machine's blocks apart (FWD-CLI-NEW-002).
	clientLabel string
	// appClient: the connection is the terminal UI, which says so in its
	// hello as an app does.
	appClient bool
	server    string
	client    string
	autostart bool
	timeout   time.Duration
	color     colorMode
	verbose   int
	stdout    io.Writer
	stderr    io.Writer

	// resolved is the address that answered for a host label given to -S
	// (HOSTS-CLI-006).
	resolved *clientcore.Endpoint
	// resumeToken, when set, is offered in the hello to take back an earlier
	// client (SRV-CLIENT-005); the terminal UI sets it after a crash.
	resumeToken string
}

// env returns NEMO_name, falling back to REX_name (constitution §4.3).
func env(name string) string {
	if v := os.Getenv("NEMO_" + name); v != "" {
		return v
	}
	return os.Getenv("REX_" + name)
}

// Main runs the CLI and returns the process exit code.
func Main(args []string) int {
	g := &globals{stdout: os.Stdout, stderr: os.Stderr}
	root := newRoot(g)
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	var se silentExit
	if errors.As(err, &se) {
		return int(se)
	}
	fmt.Fprintln(g.stderr, g.errorPrefix(), err)
	var ee *exitError
	switch {
	case errors.As(err, &ee):
		if ee.code == exitUsage {
			printUsageHint(g.stderr, cmd)
		}
		return ee.code
	case errors.As(err, new(*unreachable)):
		return exitUnreachable
	case isUsage(err):
		printUsageHint(g.stderr, cmd)
		return exitUsage
	}
	var pe *proto.Error
	if errors.As(err, &pe) && (pe.Code == "not_found" || pe.Code == "session_not_found") {
		return exitTarget
	}
	return exitFailure
}

func isUsage(err error) bool {
	s := err.Error()
	for _, p := range []string{"unknown flag", "unknown command", "unknown shorthand", "accepts ", "requires at least", "invalid argument", "flag needs an argument", "required flag", "if any flags in the group", "at least one of the flags in the group"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func newRoot(g *globals) *cobra.Command {
	root := &cobra.Command{
		Use:           "nemo",
		Short:         "nemo: an open source terminal multiplexer compatible with Rex",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	pf := root.PersistentFlags()
	pf.StringVarP(&g.server, "server", "S", "", "connect to SERVER: a socket path, unix://PATH, or ssh://[USER@]HOST[:PORT][/SOCKET]")
	pf.StringVarP(&g.client, "client", "C", "", "target the client named CLIENT (its label or its ID)")
	pf.BoolVar(&g.autostart, "autostart", true, "start a missing local server")
	pf.DurationVar(&g.timeout, "timeout", 10*time.Second, "give up connecting, or on any one-shot request, after `DURATION`")
	g.color = colorAuto
	pf.Var(&g.color, "color", "use color `WHEN`: auto, always or never")
	pf.CountVarP(&g.verbose, "verbose", "v", "say more about what happens (repeatable)")
	root.AddCommand(
		newServerCmd(g), newVersionCmd(g), newWhoamiCmd(g),
		newLsCmd(g), newNewCmd(g), newKillCmd(g), newSessionCmd(g), newWindowCmd(g), newBlockCmd(g),
		newRunCmd(g), newSplitCmd(g), newSendCmd(g), newSendKeyCmd(g), newCaptureCmd(g),
		newFocusCmd(g), newZoomCmd(g), newMoveCmd(g), newSwapCmd(g), newResizeCmd(g), newWaitCmd(g), newEventsCmd(g), newAPICmd(g), newAttachCmd(g),
		newGhosttyCmd(g), newSkillCmd(g), newTerminfoCmd(g), newInternalCmd(g), newHostsCmd(g), newCpCmd(g), newForwardCmd(g),
		newDoCmd(g), newConfigCmd(g), newKeymapCmd(g), newActionsCmd(g), newPluginCmd(g),
	)
	addMoreCommands(g, root)
	return root
}

// ---- locations ------------------------------------------------------------

func defaultRuntimeDir() string {
	if d := env("RUNTIME_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "nemo")
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "nemo")
	}
	return filepath.Join(home, ".local", "state", "nemo", "run")
}

// defaultEndpoint implements SRV-LISTEN-001.
func defaultEndpoint() clientcore.Endpoint {
	return clientcore.Endpoint{Network: "unix", Address: filepath.Join(defaultRuntimeDir(), "server.sock")}
}

func defaultStateDir() string {
	if d := env("STATE_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "nemo", "state")
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "nemo")
	}
	return filepath.Join(home, ".local", "state", "nemo")
}

func defaultConfigPath() string {
	if p := env("CONFIG"); p != "" {
		return p
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "nemo", "init.lua")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "nemo", "init.lua")
}

// endpoint picks the server: -S, then NEMO_SERVER/REX_SERVER, then the
// default socket.
func (g *globals) endpoint() (clientcore.Endpoint, bool, error) {
	if g.resolved != nil {
		return *g.resolved, false, nil
	}
	s := g.serverValue()
	if s == "" {
		return defaultEndpoint(), true, nil
	}
	// Forwards, and the far sockets they lead to, live beside the local
	// socket (SSH-FWD-001, SSH-FIND-003).
	ep, err := parseAddress(s)
	return ep, false, err
}

// serverValue is -S, else NEMO_SERVER or REX_SERVER.
func (g *globals) serverValue() string {
	if g.server != "" {
		return g.server
	}
	return env("SERVER")
}

// dial connects, starting the local server when allowed.
func (g *globals) dial(ctx context.Context, start bool) (*clientcore.Conn, error) {
	if s := g.serverValue(); isLabel(s) && g.resolved == nil {
		ctx, cancel := context.WithTimeout(ctx, g.timeout)
		defer cancel()
		return g.dialLabel(ctx, s)
	}
	ep, isDefault, err := g.endpoint()
	if err != nil {
		return nil, exitErr(exitUsage, err)
	}
	return g.dialEndpoint(ctx, ep, isDefault, start)
}

// dialEndpoint connects to ep, starting the default server when allowed.
func (g *globals) dialEndpoint(ctx context.Context, ep clientcore.Endpoint, isDefault, start bool) (*clientcore.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	conn, err := clientcore.DialResume(ctx, ep, g.clientInfo(), g.resumeToken)
	if err == nil {
		rememberPane(conn, g.paneContext())
		return conn, nil
	}
	var sshErr *clientcore.SSHError
	if errors.As(err, &sshErr) || ep.Network == "ssh" {
		return nil, &unreachable{fmt.Errorf("connecting to %s: %w", ep, err)}
	}
	if errors.Is(err, clientcore.ErrSocketPathTooLong) {
		// CLI-CONN-003: no server could listen there either, so none is
		// started; the no-server message says what the reference says,
		// and the reason follows it.
		if !isDefault {
			return nil, &unreachable{noServerError(ep, isDefault, !g.autostart, err)}
		}
		// The default socket's path comes from the home or state
		// directory, so the way out is a shorter one, or another socket.
		return nil, &unreachable{fmt.Errorf("%w; set NEMO_RUNTIME_DIR to a shorter directory, or name a shorter socket with --server", err)}
	}
	if !start || !g.autostart || !isDefault {
		return nil, &unreachable{noServerError(ep, isDefault, !g.autostart, err)}
	}
	if err := startDetachedServer(); err != nil {
		return nil, &unreachable{fmt.Errorf("starting server: %w", err)}
	}
	for ctx.Err() == nil {
		if conn, err = clientcore.DialResume(ctx, ep, g.clientInfo(), g.resumeToken); err == nil {
			rememberPane(conn, g.paneContext())
			return conn, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, &unreachable{err}
}

// startDetachedServer runs "nemo server run" in its own session, logging to
// the state directory.
func startDetachedServer(runArgs ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logDir := defaultStateDir()
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(logDir, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(self, append([]string{"server", "run"}, runArgs...)...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// A relative --cwd is taken from the server's working directory
	// (TERM-SPAWN-001): start it in the home directory, not wherever this
	// command happened to run.
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	// The server must not inherit pane variables of the shell that started it.
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "NEMO_BLOCK", "NEMO_SESSION", "NEMO_SERVER", "NEMO_CLIENT":
			continue // pane identity never leaks into the server
		}
		if !strings.HasPrefix(k, "REX_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// ---- output ---------------------------------------------------------------

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// printRaw indents a JSON reply keeping the server's key order.
func printRaw(w io.Writer, raw []byte) error {
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return err
	}
	b.WriteByte('\n')
	_, err := w.Write(b.Bytes())
	return err
}

// ctx returns a request context bounded by --timeout.
func (g *globals) ctx(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, g.timeout)
}

// printUsageHint follows a usage error with the command's usage line and
// where to read more, as the reference does (CLI-OUT-002).
func printUsageHint(w io.Writer, cmd *cobra.Command) {
	if cmd == nil {
		return
	}
	fmt.Fprintf(w, "\nUsage:\n  %s\n\nRun \"%s --help\" for more information.\n", usageLine(cmd), cmd.CommandPath())
}

// clientInfo is how this run identifies itself to servers.
func (g *globals) clientInfo() proto.ClientInfo {
	info := clientcore.DefaultClientInfo(Version)
	if g.appClient {
		info.Kind, info.Name = "app", "nemo"
	}
	info.Label = g.clientLabel
	return info
}
