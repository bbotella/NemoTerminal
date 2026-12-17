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

	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/spf13/cobra"
)

func newServerCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "server", Short: "Run and manage the nemo server"}
	cmd.AddCommand(newServerRunCmd(g), newServerStopCmd(g), newServerStatusCmd(g))
	return cmd
}

func newServerRunCmd(g *globals) *cobra.Command {
	var listen, stateDir, config, logLevel string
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
			srv, err := server.New(server.Config{
				Listen: listen, StateDir: stateDir, ConfigPath: config, ExitEmpty: exitEmpty,
				Version: Version, Commit: Commit, BuiltAt: built,
				Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})),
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
			return srv.Serve(ctx)
		},
	}
	f := c.Flags()
	f.StringVar(&listen, "listen", "", "listen on ENDPOINT (default: the local nemo Unix socket)")
	f.StringVar(&stateDir, "state-dir", "", "store persistent server state below DIR")
	f.StringVar(&config, "config", "", "read the config file at PATH")
	f.BoolVar(&exitEmpty, "exit-empty", false, "stop when no sessions or control connections remain")
	f.BoolVar(&restore, "restore", true, "restore the saved sessions (false starts without them and saves nothing)")
	f.StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn or error")
	return c
}

func newServerStopCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the local server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			conn, err := g.dial(cmd.Context(), false)
			if err != nil {
				var ue *unreachable
				if errors.As(err, &ue) {
					fmt.Fprintln(cmd.OutOrStdout(), "No server is running.")
					return nil
				}
				return err
			}
			defer conn.Close()
			return conn.Call(cmd.Context(), "server.stop", nil, nil)
		},
	}
}
