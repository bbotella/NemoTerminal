// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/mesh"
	"github.com/bbotella/NemoTerminal/internal/netconfig"
	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"
)

type networkFlags struct {
	enabled                       bool
	keyFile, relayURL, pairHelper string
	options                       proto.TailscaleOptions
	host                          mesh.HostOptions
}

func (n *networkFlags) bind(cmd *cobra.Command, start bool) {
	f := cmd.Flags()
	prefix := ""
	if start {
		prefix = "tailscale-"
		f.BoolVar(&n.enabled, "tailscale", false, "serve over a dedicated Tailscale node")
		f.StringArrayVar(&n.host.Listen, "extra-listen", nil, "listen at tailnet://:PORT or tailnet-serve:///absolute/socket (repeatable)")
		f.StringVar(&n.host.Socket, "tailscaled-socket", "", "connect to the local daemon at PATH")
		f.BoolVar(&n.host.AllowIdentified, "tailnet-allow-identified", false, "admit other identified users of the host tailnet")
		f.StringVar(&n.pairHelper, "pair-helper", "", "use native for Nemo links or the absolute path to a local rex-net-pair executable")
		f.StringVar(&n.relayURL, "pair-relay-list-url", "", "use a private HTTPS relay map for device pairing")
	}
	f.StringVar(&n.options.Hostname, prefix+"hostname", "", "choose the Tailscale DNS label")
	f.StringVar(&n.options.ControlURL, prefix+"control-url", "", "use a different coordination service")
	f.StringVar(&n.keyFile, prefix+"auth-key-file", "", "read the enrollment key from FILE or - for stdin")
	f.StringArrayVar(&n.options.AdvertiseTags, prefix+"advertise-tag", nil, "advertise tag:NAME at enrollment (repeatable)")
	f.BoolVar(&n.options.AllowMembers, prefix+"allow-tailnet-members", false, "admit other members permitted by the tailnet policy")
	f.BoolVar(&n.options.Outbound, prefix+"outbound", false, "allow outgoing connections to nodes in the network map")
}

func keyInput(input io.Reader, file string) (string, error) {
	if file == "" {
		return "", nil
	}
	if file != "-" {
		f, e := os.Open(file)
		if e != nil {
			return "", e
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() {
			return "", errors.New("expected a regular file for the Tailscale key")
		}
		input = f
	}
	b, e := io.ReadAll(io.LimitReader(input, 65537))
	defer clear(b)
	value := strings.TrimSpace(string(b))
	if e != nil || len(b) > 65536 || value == "" || strings.ContainsAny(value, "\x00\t\r\n ") {
		return "", errors.New("expected one Tailscale key")
	}
	return value, nil
}

// Validation also runs before registering a persistent startup command.
// Do not open the key file or access the network here.
func (n *networkFlags) validate() error {
	if !n.enabled && (n.keyFile != "" || n.options.Hostname != "" || len(n.options.AdvertiseTags) > 0 || n.options.AllowMembers || n.options.Outbound) {
		return errors.New("node options require --tailscale")
	}
	if e := mesh.ValidateTail(n.options); e != nil {
		return e
	}
	if n.relayURL != "" && !netconfig.RelayURL(n.relayURL) {
		return errors.New("pairing requires an HTTPS relay map URL")
	}
	if len(n.host.Listen) > 32 {
		return errors.New("too many tailnet endpoints")
	}
	seen := map[string]bool{}
	for _, ep := range n.host.Listen {
		addr, serve, e := netconfig.Listener(ep)
		if e != nil {
			return e
		}
		if serve && runtime.GOOS == "windows" {
			return errors.New("tailnet-serve requires a Unix socket")
		}
		if seen[addr] {
			return errors.New("duplicate tailnet endpoint")
		}
		seen[addr] = true
	}
	return server.ValidatePairHelper(n.pairHelper)
}

func (n *networkFlags) settings(in io.Reader) (*proto.TailscaleOptions, error) {
	if e := n.validate(); e != nil {
		return nil, e
	}
	if !n.enabled {
		return nil, nil
	}
	o := n.options
	k, e := keyInput(in, n.keyFile)
	if e != nil {
		return nil, e
	}
	o.AuthKey = k
	return &o, nil
}

// Always pass a detached process the key on a private stdin pipe.
// Its command line contains neither a key nor the path it came from.
func (n *networkFlags) background(in io.Reader) ([]string, io.Reader, error) {
	o, err := n.settings(in)
	if err != nil {
		return nil, nil, err
	}
	var args []string
	var input io.Reader
	if o != nil {
		args = append(args, "--tailscale")
		if o.Hostname != "" {
			args = append(args, "--tailscale-hostname="+o.Hostname)
		}
		if o.AllowMembers {
			args = append(args, "--tailscale-allow-tailnet-members")
		}
		if o.Outbound {
			args = append(args, "--tailscale-outbound")
		}
		if o.AuthKey != "" {
			args = append(args, "--tailscale-auth-key-file=-")
			input = strings.NewReader(o.AuthKey)
		}
		for _, tag := range o.AdvertiseTags {
			args = append(args, "--tailscale-advertise-tag="+tag)
		}
	}
	if n.options.ControlURL != "" {
		args = append(args, "--tailscale-control-url="+n.options.ControlURL)
	}
	if n.host.Socket != "" {
		args = append(args, "--tailscaled-socket="+n.host.Socket)
	}
	if n.host.AllowIdentified {
		args = append(args, "--tailnet-allow-identified")
	}
	if n.pairHelper != "" {
		args = append(args, "--pair-helper="+n.pairHelper)
	}
	if n.relayURL != "" {
		args = append(args, "--pair-relay-list-url="+n.relayURL)
	}
	for _, ep := range n.host.Listen {
		args = append(args, "--extra-listen="+ep)
	}
	return args, input, nil
}

func qr(w io.Writer, link string) error {
	code, e := qrcode.New(link, qrcode.Medium)
	if e != nil {
		return errors.New("cannot encode pairing address")
	}
	_, e = fmt.Fprint(w, code.ToSmallString(false))
	return e
}

func ownerEndpoint(c *clientcore.Conn) error {
	ep := c.Origin()
	if ep.Network != localipc.Network && ep.Network != "ssh" {
		return errors.New("network management requires a local or SSH connection")
	}
	return nil
}

func newTailscaleCmd(g *globals) *cobra.Command {
	root := &cobra.Command{Use: "tailscale", Short: "Manage the personal Tailscale node"}
	for _, op := range []struct{ name, action, help string }{
		{"on", "enable", "Start a node or change who may connect"},
		{"off", "disable", "Disconnect while keeping the login"},
		{"login", "login", "Show a sign-in link"},
		{"logout", "logout", "Sign out and stop the node"},
		{"rename NAME", "rename", "Set the node name"},
		{"pair", "pair", "Show a QR code for the HTTPS address"},
	} {
		var flags networkFlags
		var asJSON bool
		c := &cobra.Command{Use: op.name, Short: op.help, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, op.action == "enable", func(ctx context.Context, c *clientcore.Conn) error {
				if e := ownerEndpoint(c); e != nil {
					return e
				}
				method := "server.tailscale." + op.action
				var payload any
				switch op.action {
				case "enable":
					flags.enabled = true
					opt, e := flags.settings(cmd.InOrStdin())
					if e != nil {
						return e
					}
					payload = opt
				case "rename":
					payload = map[string]string{"hostname": args[0]}
				case "pair":
					method = "server.status"
				}
				var out proto.TailnetReply
				if err := c.Call(ctx, method, payload, &out); err != nil {
					return err
				}
				state := out.Status
				w := cmd.OutOrStdout()
				if op.action == "pair" {
					if state.HTTPS == nil || state.HTTPS.URL == "" {
						return errors.New("the node needs a working HTTPS address")
					}
					if asJSON {
						return printJSON(w, map[string]string{"url": state.HTTPS.URL})
					}
					if e := qr(w, state.HTTPS.URL); e != nil {
						return e
					}
					_, e := fmt.Fprintln(w, state.HTTPS.URL)
					return e
				}
				if asJSON {
					return printJSON(w, state)
				}
				showTailscale(w, state)
				return nil
			})
		}}
		if op.action == "enable" {
			flags.bind(c, false)
		}
		if op.action == "rename" {
			c.Args = cobra.ExactArgs(1)
		}
		c.Flags().BoolVar(&asJSON, "json", false, "write the response as JSON")
		root.AddCommand(c)
	}
	return root
}

func showTailscale(w io.Writer, s proto.TailscaleStatus) {
	if s.State == "" {
		s.State = "disabled"
	}
	fmt.Fprintf(w, "tailscale: %s\n", s.State)
	if s.AuthURL != "" {
		fmt.Fprintln(w, "Sign in at", s.AuthURL)
	}
	if s.HTTPS != nil {
		if s.HTTPS.URL != "" {
			fmt.Fprintln(w, "Tailscale address", s.HTTPS.URL)
		} else {
			fmt.Fprintln(w, "Tailscale HTTPS", s.HTTPS.State)
		}
	}
	if s.Error != "" {
		fmt.Fprintln(w, s.Error)
	}
}
func showNetwork(w io.Writer, status map[string]any) {
	data, _ := json.Marshal(status)
	var detail struct {
		Tailscale proto.TailscaleStatus
		Pairing   proto.PairingStatus
	}
	_ = json.Unmarshal(data, &detail)
	showTailscale(w, detail.Tailscale)
	if p := detail.Pairing; p.State != "" && p.State != "off" {
		fmt.Fprintf(w, "Pairing %s, %d devices\n", p.State, len(p.Devices))
	}
}
