// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/cli/skillguide"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Install an early, read-only path before argument count checks,
// required flags and any Run/PreRun handlers. The parser still respects
// a literal --skill passed after the command separator.
func installSkillFlag(root *cobra.Command) {
	var show bool
	root.PersistentFlags().BoolVar(&show, "skill", false, "read the guide for this command")
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if show {
			if section := skillSection(cmd); section != "" {
				fmt.Fprint(cmd.OutOrStdout(), section)
				return
			}
		}
		help(cmd, args)
	})
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		old := c.Args
		c.Args = func(cmd *cobra.Command, args []string) error {
			if show {
				return pflag.ErrHelp
			}
			if old != nil {
				return old(cmd, args)
			}
			return nil
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	for _, c := range root.Commands() {
		walk(c)
	}
}

func skillSection(c *cobra.Command) string {
	args := strings.Fields(c.CommandPath())
	if len(args) < 2 {
		return skillguide.Guide(false)
	}
	var area string
	switch args[1] {
	case "new", "run", "split", "wait":
		area = "run"
	case "session", "window", "block", "ls", "kill", "send", "send-key", "capture", "move", "zoom", "swap", "resize", "focus":
		area = "blocks"
		if len(args) > 2 && (args[1] == "session" || args[1] == "window") && args[2] == "new" {
			area = "run"
		}
	case "do", "client", "actions", "keymap":
		area = "clients"
	case "hosts", "home":
		area = "hosts"
	case "cp", "open":
		area = "files"
	case "forward", "api", "events":
		area = args[1]
	}
	return skillguide.Area(area)
}
