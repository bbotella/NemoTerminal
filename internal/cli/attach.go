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

	"github.com/bbotella/NemoTerminal/internal/keymatch"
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
		Short: "Show a session in this terminal, or one pane with -b",
		Long: `Show a session in this terminal: its windows as tabs, its panes, the
sessions beside it. Every key it takes is an action that can be rebound;
super+shift+p or ctrl+shift+p finds and runs any of them, and
ctrl+shift+q detaches. The session keeps running, and a dropped connection
is retried until it comes back.

Its settings, colours, texts, key bindings and templates live in client.lua
(nemo config client writes one with every default; nemo config check
--client checks it); client plugins beside it add more (nemo plugin). With
no session named it reopens the one it showed last. On a Rex server, panes
need a build with libghostty-vt.

With -b, show only that pane, relayed as it is; Ctrl-] detaches.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if blk == "" {
				return attachUI(cmd, g, sess)
			}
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
	// A hang-up (Ghostty closing the tab or surface) or a termination
	// request ends the attach cleanly, so the server sees the client leave
	// rather than lose its connection (ATTACH-HUP-001).
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(hup)

	errc := make(chan error, 3)
	// Input: keystrokes go to the program until the detach key. With key
	// bindings in the config, they are matched first (ATTACH-KEYS-001).
	router := &keyRouter{c: c, d: d, sessionID: t.SessionID, blockID: t.BlockID}
	kctx, kcancel := context.WithTimeout(ctx, g.timeout)
	var desc struct {
		Block clientcore.ViewBlock `json:"block"`
	}
	if c.Call(kctx, "session.describe_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, &desc) == nil {
		router.creator = desc.Block.Creator()
	}
	router.m = fetchKeymap(kctx, c)
	if router.m != nil {
		router.m.SetBlockType(router.creator)
	}
	kcancel()
	keymaps := make(chan *keymatch.Matcher)
	go watchKeymap(ctx, c, keymaps)
	chunks := make(chan []byte, 16)
	go func() {
		defer close(chunks)
		for {
			buf := make([]byte, 4096)
			n, err := in.Read(buf)
			if n > 0 {
				select {
				case chunks <- buf[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { errc <- router.runInput(ctx, chunks, keymaps) }()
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
	// However the attach ends, the user's terminal gets back the modes the
	// program may have set in it (the snapshot sets them too), and the
	// cursor goes to a fresh line.
	defer io.WriteString(out, leaveTerminal)
	for {
		select {
		case <-winch:
			resize()
		case <-hup:
			return nil
		case code := <-exit:
			if code != 0 {
				return exitErr(code, fmt.Errorf("exit status %d", code))
			}
			return nil
		case err := <-errc:
			if errors.Is(err, errDetached) {
				return nil
			}
			return fmt.Errorf("attach: %w", err)
		}
	}
}

var errDetached = errors.New("detached")

// leaveTerminal undoes what a program shown by attach -b may have set in
// the user's terminal: the input modes (keys, mouse, focus, paste), the
// alternate screen (1047, which does nothing off it; 1049 would move the
// cursor to wherever it was last saved, so after a program that used 1049
// the prompt comes back where the cursor last was on the main screen), the
// application keypad (ESC >), a hidden cursor and the colours.
const leaveTerminal = "\x1b[?1l\x1b[?9l\x1b[?66l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1005l\x1b[?1006l" +
	"\x1b[?1015l\x1b[?1016l\x1b[?2004l\x1b[?1047l\x1b>\x1b[?25h\x1b[0m\r\n"
