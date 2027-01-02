// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
)

func newLogsCmd() *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use: "logs", Short: "Show this account's server log", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f, err := os.Open(filepath.Join(serverLogDir(), "server.log"))
			if err != nil {
				return fmt.Errorf("opening the server log: %w", err)
			}
			defer f.Close()
			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer cancel()
			for {
				if _, err = io.Copy(cmd.OutOrStdout(), f); err != nil {
					return err
				}
				if !follow {
					return nil
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(300 * time.Millisecond):
				}
				off, err := f.Seek(0, io.SeekCurrent)
				if err != nil {
					return err
				}
				st, err := f.Stat()
				if err != nil {
					return err
				}
				if st.Size() < off {
					if _, err = f.Seek(0, io.SeekStart); err != nil {
						return err
					}
				}
			}
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep reading new entries")
	return cmd
}
