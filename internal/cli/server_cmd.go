// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/internal/terminfo"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// Platform policy for the server process and its future children.
var prepareServerProcess func() error

var platformCommands func(*cobra.Command)

func newServerCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "server", Short: "Run and manage the nemo server"}
	cmd.AddCommand(newServerRunCmd(g), newServerStartCmd(g), newServerStopCmd(g), newServerStatusCmd(g),
		newServerInstallCmd(g), newServerUninstallCmd(g), newDevicePolicyCmd(g), newTailscaleCmd(g))
	if platformCommands != nil {
		platformCommands(cmd)
	}
	return cmd
}

// newServerStartCmd starts a detached server unless one already answers
// (CLI-START-001).
func newServerStartCmd(g *globals) *cobra.Command {
	return serverStartWithNetwork(g, new(networkFlags))
}

func serverStartWithNetwork(g *globals, netFlags *networkFlags) *cobra.Command {
	var asJSON, exitEmpty, restore, noFS bool
	var extraEnv []string
	var stateDir, config, logLevel string
	c := &cobra.Command{
		Use:   "start",
		Short: "Start a server in the background, unless one is running",
		Long: "Start a detached server on your socket. When one already answers there, it is left as it is,\n" +
			"and the options given here do not change it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			// Start always launches the local instance. A parent terminal's
			// inherited server address must not win the status check.
			if g.server == "" {
				local := defaultEndpoint()
				g.resolved = &local
				defer func() { g.resolved = nil }()
			}
			conn, err := g.dial(ctx, false)
			startedPID := 0
			if err != nil {
				// The default socket, also when NEMO_SERVER names it, as
				// it does in every pane.
				if ep, isDefault, _ := g.endpoint(); !isDefault && ep != defaultEndpoint() {
					return err
				}
				var args []string
				f := cmd.Flags()
				for _, name := range []string{"state-dir", "config", "exit-empty", "restore", "log-level", "no-fs"} {
					if fl := f.Lookup(name); fl.Changed {
						args = append(args, "--"+name+"="+fl.Value.String())
					}
				}
				extra, envErr := extraVariables(extraEnv)
				if envErr != nil {
					return envErr
				}
				netArgs, stdin, netErr := netFlags.background(cmd.InOrStdin())
				if netErr != nil {
					return netErr
				}
				child, launchErr := startDetachedInput(stdin, extra, append(args, netArgs...)...)
				if launchErr != nil {
					return exitErr(1, fmt.Errorf("starting server: %w", launchErr))
				}
				startedPID = child.pid
				ep, _, _ := g.endpoint()
				conn, err = waitForServer(ctx, child.exited, func() (*clientcore.Conn, error) {
					return clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo(Version))
				})
				if err != nil {
					if ctx.Err() != nil {
						return &unreachable{fmt.Errorf("the server started, but did not answer at %s: %w", ep, err)}
					}
					return exitErr(1, err)
				}
			}
			defer conn.Close()
			if asJSON {
				return printStatusStarted(ctx, cmd, conn, true, false, &startedPID)
			}
			var st struct {
				PID int `json:"pid"`
			}
			if err := conn.Call(ctx, "server.status", nil, &st); err != nil {
				return err
			}
			ep, _, _ := g.endpoint()
			fmt.Fprintf(cmd.OutOrStdout(), "nemo server running at %s (pid %d)\n", ep, st.PID)
			return nil
		},
	}
	f := c.Flags()
	if runtime.GOOS == "windows" {
		f.StringArrayVar(&extraEnv, "env", nil, "pass NAME or NAME=value to a new background server")
	}
	f.BoolVar(&asJSON, "json", false, "write the server's status as JSON, with \"started\" saying whether this command started it")
	netFlags.bind(c, true)
	f.StringVar(&stateDir, "state-dir", "", "for a new server: keep saved sessions and other server files under DIR")
	f.StringVar(&config, "config", "", "for a new server: load init.lua from PATH")
	f.BoolVar(&noFS, "no-fs", false, "for a new server: disable file access")
	f.BoolVar(&exitEmpty, "exit-empty", false, "for a new server: shut down once the last session and client are gone")
	f.BoolVar(&restore, "restore", true, "for a new server: bring back saved sessions")
	f.StringVar(&logLevel, "log-level", "info", "for a new server: log level")
	return c
}

func newServerRunCmd(g *globals) *cobra.Command {
	return serverRunWithNetwork(g, new(networkFlags))
}

func serverRunWithNetwork(g *globals, netFlags *networkFlags) *cobra.Command {
	var listen, stateDir, config, logLevel, cpuProfile, memProfile string
	var exitEmpty, restore, noFS bool
	c := &cobra.Command{
		Use:   "run",
		Short: "Run the server in the foreground",
		Long: "Run the server in the foreground.\n\n" +
			"Its Go code runs on at most four threads at a time; set GOMAXPROCS in its environment to choose another number.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			capProcs()
			if listen == "" {
				listen = defaultEndpoint().String()
			}
			if stateDir == "" {
				stateDir = defaultStateDir()
			}
			if config == "" {
				config = defaultConfigPath()
			}
			built := BuiltAt
			if built == "" {
				built = buildTime()
			}
			level := slog.LevelInfo
			_ = level.UnmarshalText([]byte(logLevel))
			logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
			// The pane TERM is chosen once, at start (TI-PICK-002).
			if prepareServerProcess != nil {
				if err := prepareServerProcess(); err != nil {
					logger.Warn("could not enable on-demand files for terminals", "err", err)
				}
			}
			term := terminfo.Decision{Term: "xterm-256color", Reason: "Windows ConPTY"}
			if runtime.GOOS != "windows" {
				term = terminfo.Decide(terminfo.FromOS())
			}
			if term.TimedOut {
				logger.Warn("terminal type for new panes: ssh was too slow to answer", "term", term.Term, "reason", term.Reason)
			} else {
				logger.Info("terminal type for new panes", "term", term.Term, "reason", term.Reason)
			}
			node, err := netFlags.settings(cmd.InOrStdin())
			if err != nil {
				return err
			}
			srv, err := server.New(server.Config{NoFS: noFS,
				Tailscale: node, Tailnet: netFlags.host, PairRelayURL: netFlags.relayURL, PairHelper: netFlags.pairHelper, TailscaleControl: netFlags.options.ControlURL,
				Term:       term.Term,
				RuntimeDir: defaultRuntimeDir(), AmbientAgent: os.Getenv("SSH_AUTH_SOCK"),
				Listen: listen, StateDir: stateDir, ConfigPath: config, ExitEmpty: exitEmpty, Restore: restore,
				ResumePolicy: newRulesPolicy(),
				Version:      Version, Commit: Commit, BuiltAt: built,
				Logger: logger,
			})
			if err != nil {
				return err
			}
			if err := srv.Listen(); err != nil {
				if errors.Is(err, server.ErrAlreadyRunning) {
					return exitErr(1, err)
				}
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			done, err := startProfiles(cpuProfile, memProfile)
			if err != nil {
				return err
			}
			defer done()
			return srv.Serve(ctx)
		},
	}
	f := c.Flags()
	netFlags.bind(c, true)
	f.StringVar(&listen, "listen", "", "accept connections at ENDPOINT instead of the usual local socket")
	f.StringVar(&stateDir, "state-dir", "", "keep saved sessions and other server files under DIR")
	f.StringVar(&config, "config", "", "load init.lua from PATH instead of the usual location")
	f.BoolVar(&exitEmpty, "exit-empty", false, "shut down once the last session and the last client are gone")
	f.BoolVar(&noFS, "no-fs", false, "disable file blocks and transfers")
	f.BoolVar(&restore, "restore", true, "bring back sessions saved by the last run; =false starts empty and keeps no saves")
	f.StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn or error")
	// Development aids (tools/bench), left out of the help.
	f.StringVar(&cpuProfile, "cpuprofile", "", "write a CPU profile to FILE")
	f.StringVar(&memProfile, "memprofile", "", "write a heap profile to FILE at exit")
	_ = f.MarkHidden("cpuprofile")
	_ = f.MarkHidden("memprofile")
	return c
}

func newServerStopCmd(g *globals) *cobra.Command {
	var discard bool
	var stateDir string
	c := &cobra.Command{
		Use:   "stop",
		Short: "Stop the local server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ep, _, err := g.endpoint()
			if err != nil {
				return err
			}
			// --discard deletes the saved sessions once the server has
			// stopped, or right away when none runs (PERSIST-DISCARD-001).
			discardSaved := func() error {
				if !discard {
					return nil
				}
				dir := stateDir
				if dir == "" {
					dir = defaultStateDir()
				}
				return persist.Discard(persist.Dir(dir, ep.String()))
			}
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			conn, err := g.dial(ctx, false)
			if err != nil {
				var ue *unreachable
				if errors.As(err, &ue) {
					fmt.Fprintln(cmd.OutOrStdout(), "No server is running.")
					return discardSaved()
				}
				return err
			}
			err = conn.Call(ctx, "server.stop", nil, nil)
			if err != nil {
				conn.Close()
				return err
			}
			// Wait for the server to go away before deleting its state.
			select {
			case <-conn.Done():
			case <-ctx.Done():
			}
			conn.Close()
			gone := false
			for i := 0; i < 100; i++ {
				c2, err := clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo(Version))
				if err != nil {
					gone = true
					break
				}
				c2.Close()
				time.Sleep(50 * time.Millisecond)
			}
			if !gone {
				// Saved sessions are deleted only once the server has
				// stopped (PERSIST-DISCARD-001).
				return exitErr(1, errors.New("the server is still running; saved sessions were kept"))
			}
			fmt.Fprintln(cmd.OutOrStdout(), "nemo server stopped.")
			return discardSaved()
		},
	}
	c.Flags().BoolVar(&discard, "discard", false, "also erase what the stopped server saved, so the next start is empty")
	c.Flags().StringVar(&stateDir, "state-dir", "", "where --discard looks for saved sessions")
	return c
}
