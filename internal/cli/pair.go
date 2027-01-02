// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newPairCmd(g *globals) *cobra.Command {
	var name string
	var noWait, asJSON bool
	root := &cobra.Command{Use: "pair [LINK|-]", Short: "Invite another device or save an approved pairing", Args: cobra.MaximumNArgs(1),
		Long: "Run nemo pair on the server and read the link on the other device with nemo pair -. Compare the six digits on both devices before approving. Invitations expire in five minutes. Native links connect two Nemo installations. To use Rex links, start the server with --pair-helper /path/to/rex-net-pair.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			c, e := g.dial(ctx, true)
			if e != nil {
				return e
			}
			defer c.Close()
			if e = ownerEndpoint(c); e != nil {
				return e
			}
			if len(args) == 1 {
				link := args[0]
				if link == "-" {
					raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 16385))
					if err != nil || len(raw) > 16384 {
						return errors.New("invalid pairing link on stdin")
					}
					link = strings.TrimSpace(string(raw))
					clear(raw)
				}
				return joinPeer(cmd, c, ctx, link, name, asJSON)
			}
			in, terminal := cmd.InOrStdin().(*os.File)
			wait := !asJSON && !noWait && terminal && term.IsTerminal(int(in.Fd()))
			var result proto.PairReply
			when, cancel := context.WithTimeout(ctx, 35*time.Second)
			defer cancel()
			if e = c.Call(when, "server.pairing.open", map[string]string{"name": name}, &result); e != nil {
				return e
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), result)
			}
			w := cmd.OutOrStdout()
			if isTerminal(w) {
				if u, err := url.Parse(result.Link); err == nil && strings.HasPrefix(u.Query().Get("a"), "tc") {
					fmt.Fprintln(cmd.ErrOrStderr(), "For another Nemo installation. Rex clients require the separate rex-net-pair helper.")
				}
				if e := qr(w, result.Link); e != nil {
					return e
				}
			}
			fmt.Fprintln(w, result.Link)
			if !wait {
				return nil
			}
			return waitForDevice(ctx, cmd, g, c, result.Status.OpenUntil)
		}}
	root.Flags().StringVar(&name, "name", "", "use NAME for this server or its saved label")
	root.Flags().BoolVar(&noWait, "no-wait", false, "leave the invitation open and exit")
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "return JSON and leave new invitations open")
	for _, action := range []struct {
		use, short string
		args       cobra.PositionalArgs
	}{
		{"list", "Show waiting and approved devices", cobra.NoArgs},
		{"close", "End the open invitation", cobra.NoArgs},
		{"confirm ID|CODE", "Approve the matching request", cobra.ExactArgs(1)},
		{"reject ID|CODE", "Decline the matching request", cobra.ExactArgs(1)},
		{"remove DEVICE", "Disconnect and forget a device by name or ID prefix", cobra.ExactArgs(1)},
	} {
		c := &cobra.Command{Use: action.use, Short: action.short, Args: action.args, RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				if err := ownerEndpoint(c); err != nil {
					return err
				}
				op := cmd.Name()
				var result proto.PairReply
				if op != "close" {
					if e := c.Call(ctx, "server.status", nil, &result); e != nil {
						return e
					}
				}
				if op != "list" {
					q := map[string]string{}
					if len(args) > 0 {
						id, e := deviceID(result.Status, op, args[0])
						if e != nil {
							return e
						}
						q["device_id"] = id
					}
					result = proto.PairReply{}
					if e := c.Call(ctx, "server.pairing."+op, q, &result); e != nil {
						return e
					}
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), result)
				}
				printDevices(cmd.OutOrStdout(), result.Status)
				return nil
			})
		}}
		root.AddCommand(c)
	}
	return root
}

func deviceID(status proto.PairingStatus, op, hint string) (string, error) {
	if op != "remove" {
		if r := status.Request; r != nil && (r.DeviceID == hint || r.Code == strings.ReplaceAll(hint, " ", "") && r.Code != "") {
			return r.DeviceID, nil
		}
		return "", errors.New("no matching request")
	}
	if hint == "" {
		return "", errors.New("name a paired device")
	}
	var match string
	for _, d := range status.Devices {
		if hint == d.ID {
			return d.ID, nil
		}
		if hint == d.Name || strings.HasPrefix(d.ID, hint) || strings.HasPrefix(strings.TrimPrefix(d.ID, "nodekey:"), hint) {
			if match != "" {
				return "", errors.New("more than one device matches, use a longer ID")
			}
			match = d.ID
		}
	}
	if match == "" {
		return "", errors.New("no matching device")
	}
	return match, nil
}

func printDevices(w io.Writer, s proto.PairingStatus) {
	fmt.Fprintln(w, "Pairing", s.State)
	if s.Error != "" {
		fmt.Fprintln(w, s.Error)
	}
	if s.OpenUntil != "" {
		fmt.Fprintln(w, "Invitation expires", s.OpenUntil)
	}
	if r := s.Request; r != nil {
		fmt.Fprintf(w, "Waiting for approval  %s  %s  %s\n", r.Name, r.Code, r.DeviceID)
	}
	for _, d := range s.Devices {
		state := "offline"
		if d.Connected {
			state = "connected"
		}
		fmt.Fprintf(w, "%s  %s  %s  %s\n", d.Name, d.ID, state, d.PairedAt)
	}
	for _, guest := range s.Guests {
		fmt.Fprintln(w, "Guest", guest.ClientID, guest.ID)
	}
}

func waitForDevice(ctx context.Context, cmd *cobra.Command, g *globals, c *clientcore.Conn, until string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	defer func() {
		closing, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		var state proto.PairReply
		if c.Call(closing, "server.status", nil, &state) == nil && state.Status.OpenUntil == until {
			_ = c.Call(closing, "server.pairing.close", nil, nil)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		var status proto.PairReply
		if e := c.Call(ctx, "server.status", nil, &status); e != nil {
			return e
		}
		if status.Status.OpenUntil != until {
			return errors.New("pairing window ended")
		}
		r := status.Status.Request
		if r == nil {
			continue
		}
		approved := make(chan bool, 1)
		go func() { approved <- ask(cmd, g, false, fmt.Sprintf("Does the code %s match on %q?", r.Code, r.Name)) }()
		op := "reject"
		select {
		case yes := <-approved:
			if yes {
				op = "confirm"
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		if e := c.Call(ctx, "server.pairing."+op, map[string]string{"device_id": r.DeviceID}, nil); e != nil {
			return e
		}
		if op == "confirm" {
			fmt.Fprintln(cmd.OutOrStdout(), "Paired", r.Name)
			return nil
		}
	}
}

func joinPeer(cmd *cobra.Command, c *clientcore.Conn, ctx context.Context, link, label string, asJSON bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var request proto.JoinReply
	if e := c.Call(ctx, "nemo.pair.join", map[string]string{"link": link, "name": label}, &request); e != nil {
		return e
	}
	w := cmd.OutOrStdout()
	if asJSON {
		w = cmd.ErrOrStderr()
	}
	fmt.Fprintf(w, "Check %s on %q before confirming there.\n", request.Code, request.Name)
	var done proto.JoinReply
	if e := c.Call(ctx, "nemo.pair.complete", map[string]string{"id": request.ID}, &done); e != nil {
		return e
	}
	if asJSON {
		return printJSON(cmd.OutOrStdout(), done)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Paired with %q. Use nemo -S %q whoami\n", done.Name, done.Name)
	return nil
}
