// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// capturePage is the max_bytes capture asks for, the most a reply may carry
// (TERM-CAPTURE-001).
const capturePage = 983040

func newCaptureCmd(g *globals) *cobra.Command {
	var sess, blk, format string
	var trim, unwrap bool
	c := &cobra.Command{Use: "capture", Short: "Print a pane's screen and scrollback", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return blockCmd(cmd, g, sess, blk, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				s, err := captureText(ctx, c, t, format, trim, unwrap)
				if err != nil {
					return err
				}
				if s != "" && !strings.HasSuffix(s, "\n") {
					s += "\n"
				}
				_, err = io.WriteString(cmd.OutOrStdout(), s)
				return err
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "act on pane BLOCK")
	c.Flags().StringP("window", "w", "", "act on window WINDOW (its focused pane unless -b names one)")
	c.Flags().StringVar(&format, "format", "text", "render as text, html or vt")
	c.Flags().BoolVar(&trim, "trim", false, "drop the spaces that end each line")
	c.Flags().BoolVar(&unwrap, "unwrap", false, "join lines the terminal wrapped")
	return c
}

// captureText reads the whole output: one format request, then blob_read
// for the rest while the reply names a stored result (TERM-CAPTURE-001).
func captureText(ctx context.Context, c *clientcore.Conn, t *target, format string, trim, unwrap bool) (string, error) {
	args := map[string]any{"format": format, "max_bytes": capturePage}
	if trim {
		args["trim"] = true
	}
	if unwrap {
		args["unwrap"] = true
	}
	var first struct {
		Content string `json:"content"`
		ID      int    `json:"id"`
		Total   int    `json:"total"`
	}
	if err := blockMethod(ctx, c, t, "format", args, &first); err != nil {
		return "", err
	}
	if first.ID == 0 {
		return first.Content, nil
	}
	var all strings.Builder
	all.WriteString(first.Content)
	for {
		var r struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		if err := blockMethod(ctx, c, t, "blob_read", map[string]any{"id": first.ID, "offset": all.Len(), "max_bytes": capturePage}, &r); err != nil {
			return "", err
		}
		all.WriteString(r.Data)
		if r.EOF || r.Data == "" {
			return all.String(), nil
		}
	}
}
