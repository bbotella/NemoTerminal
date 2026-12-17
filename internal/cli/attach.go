// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// newAttachCmd is the single-pane relay of Option B (feature 013).
func newAttachCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use: "attach", Short: "Show one pane in this terminal (not implemented yet)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return errors.New("nemo attach is not implemented yet (feature 013)")
		},
	}
}
