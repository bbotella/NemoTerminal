// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

type policyCheck struct {
	Running  bool     `json:"running"`
	Endpoint string   `json:"endpoint"`
	Version  string   `json:"rex_version,omitempty"`
	Applies  bool     `json:"applies_policy"`
	Problems []string `json:"problems"`
}

func (g *globals) checkPolicy(ctx context.Context, want devicepolicy.Policy) (*policyCheck, error) {
	ep, def, err := g.endpoint()
	if err != nil {
		return nil, err
	}
	if ep.Network != localipc.Network {
		return nil, fmt.Errorf("device-policy --check requires a local socket")
	}
	out := &policyCheck{Endpoint: ep.String(), Problems: []string{}}
	conn, err := clientcore.Dial(ctx, ep, g.clientInfo())
	if err != nil {
		if def {
			if _, e := os.Lstat(ep.Address); os.IsNotExist(e) {
				out.Applies = true
				return out, nil
			}
		}
		out.Problems = append(out.Problems, err.Error())
		return out, nil
	}
	defer conn.Close()
	out.Running = true
	var version struct {
		Version string `json:"rex_version"`
	}
	if e := conn.Call(ctx, "server.version", nil, &version); e != nil {
		return nil, e
	}
	out.Version = version.Version
	var status struct {
		Revision           int                  `json:"api_revision"`
		Policy             *devicepolicy.Policy `json:"device_policy"`
		Listeners          []struct{ Transport, Admission string }
		Tailscale, Pairing struct{ State string }
	}
	if e := conn.Call(ctx, "server.status", nil, &status); e != nil {
		return nil, e
	}
	if status.Policy == nil {
		if want.Managed || status.Revision <= 31 {
			out.Problems = append(out.Problems, "server did not report its policy")
		}
	} else if !samePolicy(want, *status.Policy) {
		out.Problems = append(out.Problems, "server has not applied the current policy")
	}
	for _, l := range status.Listeners {
		if l.Transport == localipc.Network {
			continue
		}
		if !want.Remote.Allowed || !want.Anonymous.Allowed && l.Admission == "anonymous" || !want.Tailscale.Allowed && strings.HasPrefix(l.Transport, "tail") {
			out.Problems = append(out.Problems, "listener forbidden by policy: "+l.Transport)
		}
	}
	if !want.Pairing.Allowed && status.Pairing.State == "on" {
		out.Problems = append(out.Problems, "pairing is active")
	}
	if !want.Tailscale.Allowed && status.Tailscale.State == "running" {
		out.Problems = append(out.Problems, "tailscale is active")
	}
	out.Applies = len(out.Problems) == 0
	return out, nil
}

func samePolicy(a, b devicepolicy.Policy) bool {
	return a.Managed == b.Managed && a.ManagedBy == b.ManagedBy && a.Minimum == b.Minimum && a.Untrusted == b.Untrusted &&
		a.Remote.Allowed == b.Remote.Allowed && a.Anonymous.Allowed == b.Anonymous.Allowed && a.Tailscale.Allowed == b.Tailscale.Allowed &&
		a.Pairing.Allowed == b.Pairing.Allowed && a.NetworkPlugins.Allowed == b.NetworkPlugins.Allowed &&
		a.Origins.Any == b.Origins.Any && slices.Equal(a.Origins.Patterns, b.Origins.Patterns)
}

func writePolicy(w io.Writer, p devicepolicy.Policy, full bool) {
	summary := "none"
	if p.Managed {
		summary = "managed"
		if p.ManagedBy != "" {
			summary += " by " + p.ManagedBy
		}
	}
	if p.Untrusted {
		summary = "untrusted"
	}
	fmt.Fprintf(w, "policy: %s\n", summary)
	if !full && !p.Managed {
		return
	}
	for _, a := range []struct {
		name    string
		feature devicepolicy.Decision
	}{
		{"remote access", p.Remote}, {"tailscale", p.Tailscale}, {"anonymous listeners", p.Anonymous}, {"pairing", p.Pairing}, {"network plugins", p.NetworkPlugins},
	} {
		state := "allowed"
		if !a.feature.Allowed {
			state = "locked"
			if a.feature.Reason != "" {
				state += ": " + a.feature.Reason
			}
		}
		fmt.Fprintf(w, "%s: %s\n", a.name, state)
	}
	origins := "any"
	if !p.Origins.Any {
		origins = strings.Join(p.Origins.Patterns, ", ")
		if origins == "" {
			origins = "none"
		}
	}
	fmt.Fprintf(w, "websocket origins: %s\n", origins)
}

// fillStatusPolicy restores the CLI display default omitted by the peer.
// It does not participate in policy checks or authorisation.
func fillStatusPolicy(status map[string]any) {
	rev, _ := status["api_revision"].(float64)
	if _, present := status["device_policy"]; !present && rev > 31 {
		status["device_policy"] = devicepolicy.Unmanaged()
	}
}

func showStatusPolicy(w io.Writer, status map[string]any) {
	if v, ok := status["device_policy"]; ok && v != nil {
		b, _ := json.Marshal(v)
		var p devicepolicy.Policy
		if json.Unmarshal(b, &p) == nil {
			writePolicy(w, p, false)
		}
	}
}

func newDevicePolicyCmd(g *globals) *cobra.Command {
	var asJSON, check bool
	c := &cobra.Command{
		Use:   "device-policy",
		Short: "Show administrator restrictions on this machine",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			result := struct {
				devicepolicy.Report
				Server *policyCheck `json:"server,omitempty"`
			}{Report: devicepolicy.Read(Version)}
			if check {
				ctx, cancel := g.ctx(cmd.Context())
				defer cancel()
				status, err := g.checkPolicy(ctx, result.Policy)
				if err != nil {
					return err
				}
				result.Server = status
			}
			w := cmd.OutOrStdout()
			if asJSON {
				if e := printJSON(w, result); e != nil {
					return e
				}
			} else {
				writePolicy(w, result.Policy, true)
				for _, st := range result.Stores {
					scope := ""
					switch st.Scope {
					case "machine":
						scope = " (whole Mac)"
					case "user":
						scope = " (this user only)"
					}
					fmt.Fprintf(w, "store: %s %s%s: %s\n", st.Kind, st.Location, scope, st.State)
					if st.Error != "" {
						fmt.Fprintf(w, "store problem: %s\n", st.Error)
					}
				}
				for _, msg := range result.Warnings {
					fmt.Fprintf(w, "warning: %s\n", msg)
				}
				if srv := result.Server; srv != nil {
					label := "applies the policy"
					if !srv.Applies {
						label = "does not apply the policy"
					} else if !srv.Running {
						label = "not running"
					}
					fmt.Fprintf(w, "server: %s: %s\n", srv.Endpoint, label)
					for _, msg := range srv.Problems {
						fmt.Fprintf(w, "server problem: %s\n", msg)
					}
				}
			}
			if result.Untrusted || result.Server != nil && !result.Server.Applies {
				return silentExit(1)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write a JSON report")
	c.Flags().BoolVar(&check, "check", false, "verify the running local server without starting it")
	return c
}
