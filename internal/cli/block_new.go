// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

func newBlockNewCmd(g *globals) *cobra.Command {
	var sess, win, anchor, dir, label, host string
	var ratio int
	var focus, asJSON bool
	c := &cobra.Command{
		Use: "new FLAVOR [OPTIONS]", Short: "Split a pane and run a block of the given flavor",
		Long: "Choose a flavor from 'nemo block types'. Options may be a JSON object, @file, or - for stdin.",
		Args: cobra.RangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
			block := map[string]any{"flavor": args[0]}
			if label != "" {
				block["label"] = label
			}
			if len(args) == 2 {
				opt, err := readBlockOptions(cmd, args[1])
				if err != nil {
					return err
				}
				block["options"] = opt
			}
			return splitBlock(cmd, g, sess, win, anchor, dir, ratio, block, host, focus, asJSON, false)
		}}
	f := c.Flags()
	f.StringVarP(&sess, "session", "s", "", "act on session SESSION")
	f.StringVarP(&win, "window", "w", "", "use window WINDOW")
	f.StringVarP(&anchor, "block", "b", "", "split pane BLOCK")
	f.StringVarP(&host, "host", "H", "", "run on a registered HOST")
	f.StringVar(&label, "label", "", "label the new block")
	f.StringVar(&dir, "split", "right", "place the new pane to the left, right, above or below")
	f.IntVar(&ratio, "ratio", 50, "give the new pane this percentage of the split")
	f.BoolVar(&focus, "focus", true, "focus the new block")
	f.BoolVar(&asJSON, "json", false, "write the full split result")
	return c
}

func serverHostLabels(ctx context.Context, c *clientcore.Conn) map[string]string {
	out := map[string]string{}
	if l, err := fetchHosts(ctx, c); err == nil {
		for _, h := range l.Hosts {
			out[h.ID] = h.Label
		}
	}
	return out
}

// Placement is relative to the server receiving the request, which can
// have a different host list from the machine where the CLI runs.
func blockHost(ctx context.Context, c *clientcore.Conn, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if c.Welcome.APIRevision <= 31 {
		return "", fmt.Errorf("this server cannot run blocks on host %q", name)
	}
	list, err := fetchHosts(ctx, c)
	if err != nil {
		return "", err
	}
	for _, h := range list.Hosts {
		if strings.EqualFold(name, h.Label) || name == h.ID {
			return h.ID, nil
		}
	}
	var match string
	for _, h := range list.Hosts {
		if strings.HasPrefix(strings.TrimPrefix(h.ID, "host:"), name) || strings.HasSuffix(h.ID, name) {
			if match != "" {
				return "", exitErr(3, fmt.Errorf("ambiguous host %q", name))
			}
			match = h.ID
		}
	}
	if match == "" {
		return "", exitErr(3, fmt.Errorf("the server has no host %q in its host list", name))
	}
	return match, nil
}

func setBlockHost(ctx context.Context, c *clientcore.Conn, block map[string]any, name string) error {
	id, err := blockHost(ctx, c, name)
	if err != nil {
		return err
	}
	if id != "" {
		block["host"] = id
	}
	return nil
}
