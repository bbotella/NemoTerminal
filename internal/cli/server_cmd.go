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
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/internal/terminfo"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

func newServerCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "server", Short: "Run and manage the nemo server"}
	cmd.AddCommand(newServerRunCmd(g), newServerStopCmd(g), newServerStatusCmd(g))
	return cmd
}

func newServerRunCmd(g *globals) *cobra.Command {
	var listen, stateDir, config, logLevel, cpuProfile, memProfile string
	var exitEmpty, restore bool
	c := &cobra.Command{
		Use:   "run",
		Short: "Run the server in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			term := terminfo.Decide(terminfo.FromOS())
			if term.TimedOut {
				logger.Warn("terminal type for new panes: ssh was too slow to answer", "term", term.Term, "reason", term.Reason)
			} else {
				logger.Info("terminal type for new panes", "term", term.Term, "reason", term.Reason)
			}
			srv, err := server.New(server.Config{
				Term:   term.Term,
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
	f.StringVar(&listen, "listen", "", "accept connections at ENDPOINT instead of the usual local socket")
	f.StringVar(&stateDir, "state-dir", "", "keep saved sessions and other server files under DIR")
	f.StringVar(&config, "config", "", "load init.lua from PATH instead of the usual location")
	f.BoolVar(&exitEmpty, "exit-empty", false, "shut down once the last session and the last client are gone")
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
