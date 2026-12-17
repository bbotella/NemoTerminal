// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// detachKey ends attach without touching the block (ATTACH-DETACH-001):
// Ctrl-] (0x1d), as in telnet.
const detachKey = 0x1d

// newAttachCmd shows one pane in this terminal (feature 013, Option B: each
// Ghostty split runs one attach).
func newAttachCmd(g *globals) *cobra.Command {
	var sess, blk string
	c := &cobra.Command{
		Use:   "attach",
		Short: "Show one pane in this terminal; Ctrl-] detaches",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return attachBlock(cmd, g, sess, blk)
		},
	}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "show pane BLOCK")
	return c
}

func attachBlock(cmd *cobra.Command, g *globals, sess, blk string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dctx, dcancel := context.WithTimeout(ctx, g.timeout)
	c, err := g.dial(dctx, true)
	if err != nil {
		dcancel()
		return err
	}
	defer c.Close()
	t, err := resolveBlock(dctx, c, sess, blk)
	if err == nil {
		err = attach(dctx, c, t.SessionID)
	}
	var d *clientcore.DataConn
	if err == nil {
		d, err = c.OpenTerminal(dctx, t.SessionID, t.BlockID)
	}
	dcancel()
	if err != nil {
		return err
	}
	defer d.Close()

	in, out := os.Stdin, cmd.OutOrStdout()
	if term.IsTerminal(int(in.Fd())) {
		old, err := term.MakeRaw(int(in.Fd()))
		if err != nil {
			return err
		}
		defer term.Restore(int(in.Fd()), old)
	}
	resize := func() {
		if cols, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			_ = d.Resize(ctx, cols, rows)
		}
	}
	resize()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)

	errc := make(chan error, 2)
	// Input: keystrokes go to the program until the detach key.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
			for i := 0; i < n; i++ {
				if buf[i] == detachKey {
					if i > 0 {
						_ = d.Input(ctx, buf[:i])
					}
					errc <- errDetached
					return
				}
			}
			if n > 0 {
				if err := d.Input(ctx, buf[:n]); err != nil {
					errc <- err
					return
				}
			}
			if err != nil {
				errc <- errDetached
				return
			}
		}
	}()
	// Output: the snapshot, then the program's bytes.
	exit := make(chan int, 1)
	go func() {
		for {
			f, err := d.Read(ctx)
			if err != nil {
				errc <- err
				return
			}
			switch f.Kind {
			case proto.FrameSnapshot, proto.FrameOutput:
				if _, err := out.Write(f.Data); err != nil {
					errc <- err
					return
				}
			case proto.FrameExit:
				exit <- f.ExitCode
				return
			}
		}
	}()
	for {
		select {
		case <-winch:
			resize()
		case code := <-exit:
			// Leave the cursor on a fresh line in the user's terminal.
			io.WriteString(out, "\x1b[0m\r\n")
			if code != 0 {
				return exitErr(code, fmt.Errorf("exit status %d", code))
			}
			return nil
		case err := <-errc:
			io.WriteString(out, "\x1b[0m\r\n")
			if errors.Is(err, errDetached) {
				return nil
			}
			return fmt.Errorf("attach: %w", err)
		}
	}
}

var errDetached = errors.New("detached")
