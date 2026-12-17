// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// Layout commands (spec/features/017-layout-ops): focus, zoom, move, swap and
// resize at the top level, and their block, window and session forms.

// scopedResult is one target.resolve result, with the reason a scope failed.
type scopedResult struct {
	Query  string  `json:"query"`
	Status string  `json:"status"`
	Target *target `json:"target"`
	Reason string  `json:"reason"`
}

// resolveScoped resolves several queries of the given kinds within a session
// and, for blocks, a window (LAYOUT-RESOLVE-001).
func resolveScoped(ctx context.Context, c *clientcore.Conn, kinds, queries []string, sess, win string) ([]scopedResult, error) {
	req := map[string]any{"kinds": kinds, "queries": queries}
	scope := map[string]string{}
	if sess != "" {
		scope["session"] = sess
	}
	if win != "" {
		scope["window"] = win
	}
	if len(scope) > 0 {
		req["scope"] = scope
	}
	var out struct {
		Results []scopedResult `json:"results"`
	}
	if err := c.Call(ctx, "target.resolve", req, &out); err != nil {
		return nil, err
	}
	if len(out.Results) != len(queries) {
		return nil, fmt.Errorf("target.resolve returned %d results", len(out.Results))
	}
	return out.Results, nil
}

// check turns an unresolved result into the CLI's target error (exit 3).
func (r scopedResult) check(kind string) (*target, error) {
	if r.Status == "resolved" && r.Target != nil {
		return r.Target, nil
	}
	name := fmt.Sprintf("%q", r.Query)
	if r.Query == "" {
		name = "default"
	}
	msg := fmt.Sprintf("%s target %s %s", kind, name, statusText(r.Status))
	if r.Reason != "" {
		msg += ": " + r.Reason
	}
	return nil, exitErr(exitTarget, errors.New(msg))
}

// blockQuery is the block a command acts on when BLOCK is left out: the
// caller's own block when no session or window is named, else the focused
// block in scope.
func blockQuery(arg, sess, win string) string {
	if arg != "" || sess != "" || win != "" {
		return arg
	}
	return env("BLOCK")
}

// resolveBlocks resolves block queries in scope and fails on the first one
// that does not resolve.
func resolveBlocks(ctx context.Context, c *clientcore.Conn, sess, win string, queries ...string) ([]*target, error) {
	rs, err := resolveScoped(ctx, c, []string{"block"}, queries, sessionQuery(sess), win)
	if err != nil {
		return nil, err
	}
	out := make([]*target, len(rs))
	for i, r := range rs {
		if out[i], err = r.check("block"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func usageErr(format string, args ...any) error {
	return exitErr(exitUsage, fmt.Errorf(format, args...))
}

// ---- focus ----------------------------------------------------------------------

// focusMethods maps the direction words of focus to their methods.
var focusMethods = map[string]string{
	"left": "session.focus_direction", "right": "session.focus_direction",
	"up": "session.focus_direction", "down": "session.focus_direction",
	"next": "session.focus_next_pane", "prev": "session.focus_previous_pane",
}

func newFocusCmd(g *globals) *cobra.Command {
	var sess, win string
	var wrap bool
	c := &cobra.Command{
		Use:   "focus TARGET|DIRECTION",
		Short: "Focus a block or window",
		Long: `Move the focus to a block or a window, or step it from the focused block.

left, right, up and down pick the nearest block on that side; next and prev
follow the layout order. At an edge nothing changes unless --wrap is given,
which carries on from the opposite side. Any other argument is a block or
window, given as its ID, the end of its ID, or its label; a positive number
is a window's place in the order. With -w, the argument names a block of that window.`,
		Args: func(_ *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return usageErr("direction or target is required")
			case len(args) > 1:
				return usageErr("accepts 1 arg, received %d", len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := args[0]
			method, isDir := focusMethods[arg]
			if isDir && win != "" {
				return usageErr("--window cannot be used with directions, next, or prev")
			}
			if !isDir && wrap {
				return usageErr("--wrap can only be used with directions, next, or prev")
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				if isDir {
					sid, err := resolveSession(ctx, c, sess)
					if err != nil {
						return err
					}
					if err := attach(ctx, c, sid); err != nil {
						return err
					}
					req := map[string]any{"session_id": sid}
					if method == "session.focus_direction" {
						req["direction"] = arg
					}
					if wrap {
						req["wrap"] = true
					}
					return c.Call(ctx, method, req, nil)
				}
				if win != "" {
					ts, err := resolveBlocks(ctx, c, sess, win, arg)
					if err != nil {
						return err
					}
					return focusBlock(ctx, c, ts[0])
				}
				rs, err := resolveScoped(ctx, c, []string{"block", "window"}, []string{arg}, sessionQuery(sess), "")
				if err != nil {
					return err
				}
				r := rs[0]
				switch r.Status {
				case "resolved":
				case "ambiguous":
					return exitErr(exitTarget, fmt.Errorf("block or window target %q is ambiguous", arg))
				default:
					return exitErr(exitTarget, fmt.Errorf("block or window target %q not found: no block or window matched", arg))
				}
				t := r.Target
				if t.Kind == "window" {
					if err := attach(ctx, c, t.SessionID); err != nil {
						return err
					}
					return c.Call(ctx, "session.focus_window", map[string]string{"session_id": t.SessionID, "window_id": t.WindowID}, nil)
				}
				return focusBlock(ctx, c, t)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "use session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "use window `WINDOW`")
	c.Flags().BoolVar(&wrap, "wrap", false, "at the edge, carry on from the opposite side")
	return c
}

func focusBlock(ctx context.Context, c *clientcore.Conn, t *target) error {
	if err := attach(ctx, c, t.SessionID); err != nil {
		return err
	}
	return c.Call(ctx, "session.focus_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, nil)
}

// ---- zoom -----------------------------------------------------------------------

func newZoomCmd(g *globals) *cobra.Command {
	var sess, win, blk string
	var on, off bool
	c := &cobra.Command{
		Use:   "zoom [BLOCK]",
		Short: "Show one block over its whole window",
		Long: `Show one block over its whole window, or go back to the layout.

The layout itself does not change. Without --on or --off the zoom is toggled.
BLOCK may also be given with --block; without one, the caller's own block, or
else the focused block, is zoomed.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if blk != "" {
					return usageErr("BLOCK and --block cannot be used together")
				}
				blk = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				ts, err := resolveBlocks(ctx, c, sess, win, blockQuery(blk, sess, win))
				if err != nil {
					return err
				}
				t := ts[0]
				if err := attach(ctx, c, t.SessionID); err != nil {
					return err
				}
				req := map[string]any{"session_id": t.SessionID, "block_id": t.BlockID}
				if on || off {
					req["zoom"] = on
				}
				return c.Call(ctx, "session.zoom_block", req, nil)
			})
		}}
	c.Flags().StringVarP(&blk, "block", "b", "", "select block `BLOCK`")
	c.Flags().StringVarP(&sess, "session", "s", "", "use session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "use window `WINDOW`")
	c.Flags().BoolVar(&on, "on", false, "zoom, whatever the current state")
	c.Flags().BoolVar(&off, "off", false, "unzoom, whatever the current state")
	c.MarkFlagsMutuallyExclusive("on", "off")
	return c
}

// ---- move, swap, resize ------------------------------------------------------------

// moveSides maps the direction words of move to a split direction and the
// side the moved block takes.
var moveSides = map[string][2]string{
	"right": {"horizontal", "after"}, "left": {"horizontal", "before"},
	"above": {"vertical", "before"}, "below": {"vertical", "after"},
}

func newMoveCmd(g *globals) *cobra.Command {
	var sess, win string
	var pct int
	c := &cobra.Command{
		Use:   "move [BLOCK] DIRECTION ANCHOR",
		Short: "Put a block beside another one",
		Long: `Take BLOCK out of the layout and put it beside ANCHOR.

DIRECTION is right, left, above or below: where BLOCK goes relative to ANCHOR.
Both blocks belong to one session but may sit in different windows. Without
BLOCK, the caller's own block or the focused block moves. --ratio is BLOCK's
share of the new split, in percent (1 to 99).

A block whose label is a direction word can be named by its ID or an ID suffix.`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) < 2 || len(args) > 3 {
				return usageErr("requires DIRECTION and ANCHOR, with an optional BLOCK")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			blockArg, dirWord, anchor := "", args[len(args)-2], args[len(args)-1]
			if len(args) == 3 {
				blockArg = args[0]
			}
			side, ok := moveSides[dirWord]
			if !ok {
				return usageErr("second-to-last argument must be a direction word: invalid split direction %q (want right, left, above, or below)", dirWord)
			}
			if pct < 1 || pct > 99 {
				return usageErr("--ratio takes a percentage from 1 to 99")
			}
			share := float64(pct) / 100
			if side[1] == "after" {
				share = 1 - share // the ratio is always the before part's
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				ts, err := resolveBlocks(ctx, c, sess, win, blockQuery(blockArg, sess, win), anchor)
				if err != nil {
					return err
				}
				if ts[0].BlockID == ts[1].BlockID {
					return usageErr("block and anchor are the same block")
				}
				if err := attach(ctx, c, ts[0].SessionID); err != nil {
					return err
				}
				return c.Call(ctx, "session.move_block", map[string]any{
					"session_id": ts[0].SessionID, "block_id": ts[0].BlockID, "anchor_block_id": ts[1].BlockID,
					"direction": side[0], "side": side[1], "ratio": share,
				}, nil)
			})
		}}
	c.Flags().IntVar(&pct, "ratio", 50, "share of the split, in `PCT` percent, for the block that moves")
	c.Flags().StringVarP(&sess, "session", "s", "", "use session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "use window `WINDOW`")
	return c
}

func newSwapCmd(g *globals) *cobra.Command {
	var sess, win string
	c := &cobra.Command{
		Use:   "swap BLOCK OTHER",
		Short: "Swap two blocks",
		Long: `Exchange the places of two blocks in the layout; nothing else moves.

The blocks belong to one session but may sit in different windows.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				ts, err := resolveBlocks(ctx, c, sess, win, args[0], args[1])
				if err != nil {
					return err
				}
				if err := attach(ctx, c, ts[0].SessionID); err != nil {
					return err
				}
				return c.Call(ctx, "session.swap_blocks", map[string]string{
					"session_id": ts[0].SessionID, "block_id": ts[0].BlockID, "other_block_id": ts[1].BlockID,
				}, nil)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "use session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "use window `WINDOW`")
	return c
}

// newResizeCmd mirrors the reference, where resize is a placeholder
// (LAYOUT-CLI-RESIZE-001). Splits are resized with session.resize_pane.
func newResizeCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "resize [BLOCK]",
		Short: "Resize a block",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("command %q is not implemented", cmd.CommandPath())
		}}
}

// ---- block focus, zoom, move, swap ---------------------------------------------------

// blockLayoutCmds are the layout commands under "block".
func blockLayoutCmds(g *globals) []*cobra.Command {
	var win string
	focus := &cobra.Command{
		Use:   "focus [BLOCK]",
		Short: "Focus a block",
		Long: `Move the focus to a block, given as its ID, the end of its ID, or its label.

Without BLOCK, the caller's own block, or else the focused block, is focused.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sess, _ := cmd.Flags().GetString("session")
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				ts, err := resolveBlocks(ctx, c, sess, win, blockQuery(arg, sess, win))
				if err != nil {
					return err
				}
				return focusBlock(ctx, c, ts[0])
			})
		}}
	focus.Flags().StringVarP(&win, "window", "w", "", "use window `WINDOW`")
	return []*cobra.Command{focus, newZoomCmd(g), newMoveCmd(g), newSwapCmd(g)}
}

// ---- window focus, move -------------------------------------------------------------

func windowLayoutCmds(g *globals) []*cobra.Command {
	var wrap bool
	focus := &cobra.Command{
		Use:   "focus [WINDOW|next|prev]",
		Short: "Focus a window",
		Long: `Make a window the active one, given as its ID, the end of its ID, its label
or its place in the order, or step to the next or previous window.

Without WINDOW, the window holding the caller's own block, or else the active
window, is focused. --wrap lets next and prev go round at the ends.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sess, _ := cmd.Flags().GetString("session")
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			step := map[string]string{"next": "session.focus_next_window", "prev": "session.focus_previous_window"}[arg]
			if step == "" && wrap {
				return usageErr("--wrap can only be used with next or prev")
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				if step != "" {
					sid, err := resolveSession(ctx, c, sess)
					if err != nil {
						return err
					}
					if err := attach(ctx, c, sid); err != nil {
						return err
					}
					req := map[string]any{"session_id": sid}
					if wrap {
						req["wrap"] = true
					}
					return c.Call(ctx, step, req, nil)
				}
				t, err := resolveWindow(ctx, c, arg, sessionQuery(sess))
				if err != nil {
					return err
				}
				if err := attach(ctx, c, t.SessionID); err != nil {
					return err
				}
				return c.Call(ctx, "session.focus_window", map[string]string{"session_id": t.SessionID, "window_id": t.WindowID}, nil)
			})
		}}
	focus.Flags().BoolVar(&wrap, "wrap", false, "go round at the ends with next and prev")
	return []*cobra.Command{focus, newWindowMoveCmd(g)}
}

func resolveWindow(ctx context.Context, c *clientcore.Conn, q, sess string) (*target, error) {
	rs, err := resolveScoped(ctx, c, []string{"window"}, []string{q}, sess, "")
	if err != nil {
		return nil, err
	}
	return rs[0].check("window")
}

// sessionView reads the window IDs of a session in order.
func sessionWindows(ctx context.Context, c *clientcore.Conn, sid string) ([]string, error) {
	var v struct {
		Windows []struct {
			ID string `json:"window_id"`
		} `json:"windows"`
	}
	if err := c.Call(ctx, "session.view", map[string]string{"session_id": sid}, &v); err != nil {
		return nil, err
	}
	ids := make([]string, len(v.Windows))
	for i, w := range v.Windows {
		ids[i] = w.ID
	}
	return ids, nil
}

// placeBefore works out the "before" ID that puts moved after the item
// after, or at one-based position index, in order (LAYOUT-CLI-WINMOVE-001).
// "" means the end.
func placeBefore(order []string, moved, after string, index int) string {
	rest := make([]string, 0, len(order))
	for _, id := range order {
		if id != moved {
			rest = append(rest, id)
		}
	}
	if index > 0 {
		if index-1 < len(rest) {
			return rest[index-1]
		}
		return ""
	}
	for i, id := range order {
		if id != after {
			continue
		}
		for _, next := range order[i+1:] {
			if next != moved {
				return next
			}
		}
	}
	return ""
}

// orderFlags are the placement flags of window move and session move.
type orderFlags struct {
	before, after string
	index         int
}

func (f *orderFlags) add(c *cobra.Command, noun, letter string) {
	c.Flags().StringVar(&f.before, "before", "", fmt.Sprintf("move immediately before %s `%s`", noun, letter))
	c.Flags().StringVar(&f.after, "after", "", fmt.Sprintf("move immediately after %s `%s`", noun, letter))
	c.Flags().IntVar(&f.index, "index", 0, "place it at position `N`, counting from 1")
}

func (f *orderFlags) check(c *cobra.Command) error {
	if c.Flags().Changed("index") && f.index < 1 {
		return usageErr("--index must be a positive integer")
	}
	return nil
}

func newWindowMoveCmd(g *globals) *cobra.Command {
	var of orderFlags
	var to string
	var focus bool
	c := &cobra.Command{
		Use:   "move [WINDOW] (--before W | --after W | --index N | --to SESSION) [-s SESSION]",
		Short: "Move a window",
		Long: `Change a window's place in its session's window order, or move it, with its
running blocks, to another session.

Positions count from one, as window ls shows them; a larger index
puts it last. --to sends it to SESSION, where it goes last unless --before,
--after or --index says otherwise, and --focus makes it the active window there.
Without WINDOW, the window holding the caller's own block, or else the active
window, moves.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := of.check(cmd); err != nil {
				return err
			}
			if focus && to == "" {
				return usageErr("--focus needs --to: a move within a session keeps its active window")
			}
			sess, _ := cmd.Flags().GetString("session")
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				w, err := resolveWindow(ctx, c, arg, sessionQuery(sess))
				if err != nil {
					return err
				}
				dst := w.SessionID
				if to != "" {
					r, err := resolveScoped(ctx, c, []string{"session"}, []string{to}, "", "")
					if err != nil {
						return err
					}
					t, err := r[0].check("session")
					if err != nil {
						return err
					}
					if t.SessionID == w.SessionID {
						return errors.New("the window is already in that session; leave out --to to reorder it there")
					}
					dst = t.SessionID
				}
				var before, after string
				for _, x := range []struct {
					q   string
					out *string
				}{{of.before, &before}, {of.after, &after}} {
					if x.q == "" {
						continue
					}
					t, err := resolveWindow(ctx, c, x.q, dst)
					if err != nil {
						return err
					}
					*x.out = t.WindowID
				}
				if err := attach(ctx, c, w.SessionID); err != nil {
					return err
				}
				if dst != w.SessionID {
					if err := attach(ctx, c, dst); err != nil {
						return err
					}
				}
				if of.after != "" || of.index > 0 {
					order, err := sessionWindows(ctx, c, dst)
					if err != nil {
						return err
					}
					before = placeBefore(order, w.WindowID, after, of.index)
				}
				req := map[string]any{"session_id": w.SessionID, "window_id": w.WindowID}
				if before != "" {
					req["before_window_id"] = before
				}
				if dst == w.SessionID {
					return c.Call(ctx, "session.move_window", req, nil)
				}
				req["to_session_id"] = dst
				if focus {
					req["focus"] = true
				}
				return c.Call(ctx, "session.transfer_window", req, nil)
			})
		}}
	of.add(c, "window", "W")
	c.Flags().StringVar(&to, "to", "", "send it to `SESSION`; its programs keep running")
	c.Flags().BoolVar(&focus, "focus", false, "with --to, also make it the active window over there")
	c.MarkFlagsOneRequired("before", "after", "index", "to")
	c.MarkFlagsMutuallyExclusive("before", "after", "index")
	return c
}

// ---- session move -------------------------------------------------------------------

func newSessionMoveCmd(g *globals) *cobra.Command {
	var of orderFlags
	c := &cobra.Command{
		Use:   "move [SESSION] (--before S | --after S | --index N)",
		Short: "Move a session",
		Long: `Reorder the session list: change where a session appears in session ls.

SESSION, --before and --after name sessions by label or ID; --index is a
one-based position, and anything beyond the last place puts it last.
Moving a session to its
current place is not an error; nothing happens. Without SESSION, the session
holding the caller's own block, or else the only session, moves.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := of.check(cmd); err != nil {
				return err
			}
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				sid, err := resolveSession(ctx, c, arg)
				if err != nil {
					return err
				}
				before := ""
				if of.before != "" {
					if before, err = resolveSession(ctx, c, of.before); err != nil {
						return err
					}
				}
				if of.after != "" || of.index > 0 {
					after := ""
					if of.after != "" {
						if after, err = resolveSession(ctx, c, of.after); err != nil {
							return err
						}
					}
					var list struct {
						Sessions []struct {
							ID string `json:"session_id"`
						} `json:"sessions"`
					}
					if err := c.Call(ctx, "session.list", nil, &list); err != nil {
						return err
					}
					order := make([]string, len(list.Sessions))
					for i, s := range list.Sessions {
						order[i] = s.ID
					}
					before = placeBefore(order, sid, after, of.index)
				}
				if err := attach(ctx, c, sid); err != nil {
					return err
				}
				req := map[string]any{"session_id": sid}
				if before != "" {
					req["before_session_id"] = before
				}
				var out json.RawMessage
				return c.Call(ctx, "session.move", req, &out)
			})
		}}
	of.add(c, "session", "S")
	c.MarkFlagsOneRequired("before", "after", "index")
	c.MarkFlagsMutuallyExclusive("before", "after", "index")
	return c
}
