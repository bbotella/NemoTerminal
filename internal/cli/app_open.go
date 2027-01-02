// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// The local launcher is independent of -S, including when a terminal is
// connected to another machine. An explicit executable gets one argv item
// per folder, with no intermediate shell.
func newAppCmd(g *globals) *cobra.Command {
	return &cobra.Command{Use: "app [FOLDER]", Short: "Launch the local graphical client", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				fi, e := os.Stat(args[0])
				if os.IsNotExist(e) {
					return usageErr("%s does not exist", args[0])
				}
				if e != nil {
					return e
				}
				if !fi.IsDir() {
					return usageErr("%s is not a folder", args[0])
				}
				path, e := filepath.Abs(args[0])
				if e != nil {
					return e
				}
				args = []string{path}
			}
			var p *exec.Cmd
			app := env("APP")
			if app != "" {
				path, e := filepath.Abs(app)
				if e != nil {
					return e
				}
				if runtime.GOOS == "darwin" && strings.HasSuffix(path, ".app") {
					p = exec.Command("/usr/bin/open", append([]string{"-a", path}, args...)...)
				} else {
					p = exec.Command(path, args...)
				}
			} else if runtime.GOOS == "darwin" {
				app = "com.superlogical.rex"
				p = exec.Command("/usr/bin/open", append([]string{"-b", app}, args...)...)
			} else {
				return exitErr(exitTarget, fmt.Errorf("no graphical client selected, set NEMO_APP to its executable"))
			}
			if g.verbose > 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "Opening", safe(app))
			}
			if err := p.Start(); err != nil {
				return err
			}
			go func() { _ = p.Wait() }()
			return nil
		}}
}

type callbackForward struct {
	Port int    `json:"port"`
	Host string `json:"host"`
}

type openArgs struct {
	URL     string           `json:"url"`
	Forward *callbackForward `json:"forward,omitempty"`
}

// Only a nested HTTP URL naming a loopback listener asks the app for a
// callback. The target URL is preserved byte for byte, including its query.
// In particular an ordinary URL with a port is not a request for a tunnel.
func signInCallback(u *url.URL) *callbackForward {
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	for _, pair := range strings.Split(u.RawQuery, "&") {
		_, raw, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		text, e := url.QueryUnescape(raw)
		if e != nil {
			continue
		}
		redirect, e := url.Parse(text)
		if e != nil || redirect.User != nil || redirect.Scheme != "http" && redirect.Scheme != "https" {
			continue
		}
		name := redirect.Hostname()
		ip, err := netip.ParseAddr(name)
		if !strings.EqualFold(name, "localhost") && (err != nil || !ip.IsLoopback()) {
			continue
		}
		port, e := strconv.Atoi(redirect.Port())
		if e == nil && port > 0 && port <= 65535 {
			return &callbackForward{Port: port, Host: name}
		}
	}
	return nil
}

func openArgument(arg string) (openArgs, error) {
	if st, e := os.Stat(arg); e == nil {
		if st.IsDir() {
			return openArgs{}, usageErr("%s is a directory, and only files can be opened", arg)
		}
		if !st.Mode().IsRegular() {
			return openArgs{}, usageErr("%s is not a regular file", arg)
		}
		path, err := filepath.Abs(arg)
		if err != nil {
			return openArgs{}, err
		}
		return openArgs{URL: (&url.URL{Scheme: "file", Path: path}).String()}, nil
	}
	u, e := url.Parse(arg)
	if e != nil || u.Scheme == "" {
		return openArgs{}, exitErr(exitTarget, fmt.Errorf("%s: no such file, and not a URL", arg))
	}
	return openArgs{URL: arg, Forward: signInCallback(u)}, nil
}

func destinationApp(ctx context.Context, c *clientcore.Conn, name string, t *target) (string, error) {
	if t != nil && name == "" {
		var desc struct{ Block struct{ Owner string } }
		args := map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}
		if err := c.Call(ctx, "session.describe_block", args, &desc); err == nil && desc.Block.Owner != "" {
			var apps struct {
				Clients []struct {
					ID string `json:"client_id"`
				}
			}
			if err := c.Call(ctx, "client.list", map[string]any{"kinds": []string{"app"}}, &apps); err == nil {
				for _, app := range apps.Clients {
					if app.ID == desc.Block.Owner {
						return app.ID, nil
					}
				}
			}
		}
	}
	v, err := resolve(ctx, c, []string{"client"}, name, "")
	if err != nil {
		return "", err
	}
	if v.Status == "resolved" && v.Target != nil && v.Target.ClientID != "" {
		return v.Target.ClientID, nil
	}
	if name == "" && v.Status == "not_found" {
		return "", exitErr(exitTarget, fmt.Errorf("client target default not found: no app client is connected"))
	}
	return "", v.failure("client")
}

func newOpenCmd(g *globals) *cobra.Command {
	return &cobra.Command{Use: "open URL|FILE...", Short: "Ask an attached app to open a file or link", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			list := make([]openArgs, 0, len(args))
			for _, arg := range args {
				a, err := openArgument(arg)
				if err != nil {
					return err
				}
				list = append(list, a)
			}
			name := g.client
			if name == "" {
				name = env("CLIENT")
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				t, _ := resolveBlock(ctx, c, "", "")
				if t != nil {
					if err := attach(ctx, c, t.SessionID); err != nil {
						return err
					}
				}
				app, err := destinationApp(ctx, c, name, t)
				if err != nil {
					return err
				}
				if g.verbose > 0 {
					fmt.Fprintln(cmd.ErrOrStderr(), "Opening with", safe(app))
				}
				for _, a := range list {
					req := map[string]any{"client_id": app, "action": "client.url.open", "args": a, "origin": "cli"}
					if t != nil {
						req["session_id"] = t.SessionID
						req["block_id"] = t.BlockID
					}
					if a.Forward != nil && g.verbose > 0 {
						fmt.Fprintf(cmd.ErrOrStderr(), "Local callback on %s port %d\n", a.Forward.Host, a.Forward.Port)
					}
					if err := c.Call(ctx, "client.perform", req, nil); err != nil {
						return err
					}
				}
				return nil
			})
		}}
}
