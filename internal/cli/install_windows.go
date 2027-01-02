// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue    = "Nemo Terminal Server"
	approvalKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

func init() {
	platformInstall = windowsInstall
	platformUninstall = windowsUninstall
	platformCommands = func(cmd *cobra.Command) {
		cmd.AddCommand(newLogsCmd())
		if c, _, e := cmd.Find([]string{"install"}); e == nil {
			c.Short = "Start your server at boot or sign-in"
			c.Long = "Install a delayed Windows service for your account at boot. An administrator console and your account password are required. Use --user for your own sign-in entry. To set start options, put them after --. Omit -- to retain options or use -- alone to clear them."
			c.Flags().Lookup("user").Usage = "start at sign-in instead of boot"
		}
		if c, _, e := cmd.Find([]string{"uninstall"}); e == nil {
			c.Long = "Remove this account's Windows service and sign-in entry. Removing a service stops its server. A server launched at sign-in continues until stopped."
		}
	}
}

func validateWindowsFlags(flags []string, signIn bool) error {
	g := new(globals)
	settings := new(networkFlags)
	build := serverRunWithNetwork
	if signIn {
		build = serverStartWithNetwork
	}
	cmd := build(g, settings)
	for _, f := range flags {
		if strings.ContainsAny(f, "\x00\r\n") {
			return errors.New("invalid line break in a server option")
		}
	}
	if err := cmd.ParseFlags(flags); err != nil {
		return errors.New("invalid server options for this startup mode")
	}
	fs := cmd.Flags()
	if fs.NArg() != 0 {
		return errors.New("unexpected positional argument in server options")
	}
	for _, key := range []string{"listen", "exit-empty", "json", "help", "cpuprofile", "memprofile"} {
		if fs.Changed(key) {
			return fmt.Errorf("--%s cannot be used at Windows startup", key)
		}
	}
	if f := fs.Lookup("tailscale-auth-key-file"); f != nil && f.Value.String() == "-" {
		return errors.New("startup cannot read a key from stdin")
	}
	if err := settings.validate(); err != nil {
		return err
	}
	if signIn {
		extra, _ := fs.GetStringArray("env")
		for _, kv := range extra {
			if strings.Contains(kv, "=") || kv == "" {
				return errors.New("use --env NAME at sign-in to keep values out of the registry")
			}
		}
	}
	return nil
}

// Use the registered binary only to recognize a previous installation.
// Reinstallation always uses this executable and revalidates the options.
func startupFlags(line, verb string) ([]string, error) {
	args, err := windows.DecomposeCommandLine(line)
	if err != nil || len(args) < 3 || !filepath.IsAbs(args[0]) || !strings.EqualFold(filepath.Base(args[0]), "nemo.exe") || args[1] != "server" || args[2] != verb {
		return nil, errors.New("unrecognized Windows startup entry, leaving it untouched")
	}
	return args[3:], nil
}

func signInEntry(k registry.Key) (string, []string, error) {
	line, kind, err := k.GetStringValue(runValue)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if kind != registry.SZ {
		return "", nil, errors.New("unexpected Run entry format")
	}
	flags, err := startupFlags(line, "start")
	return line, flags, err
}

func registerSignIn(k registry.Key, exe string, flags []string, keep bool) (*localInstall, error) {
	old, saved, err := signInEntry(k)
	if err != nil {
		return nil, err
	}
	if keep {
		flags = saved
	}
	if err := validateWindowsFlags(flags, true); err != nil {
		return nil, err
	}
	line := windows.ComposeCommandLine(append([]string{exe, "server", "start"}, flags...))
	if _, err := startupFlags(line, "start"); err != nil {
		return nil, err
	}
	value, err := windows.UTF16FromString(line)
	if err != nil || len(value) > 260 {
		return nil, errors.New("the sign-in command exceeds the Windows Run limit")
	}
	r := &localInstall{Unit: `HKCU\` + runKey + `\` + runValue, Flags: flags, Status: "current", Linger: "skipped"}
	if old != line {
		if err := k.SetStringValue(runValue, line); err != nil {
			return nil, err
		}
		r.Status = "written"
	}
	return r, nil
}

func removeSignIn(k registry.Key) error {
	line, _, err := signInEntry(k)
	if err != nil || line == "" {
		return err
	}
	return k.DeleteValue(runValue)
}

func signInDisabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, approvalKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	b, _, e := k.GetBinaryValue(runValue)
	return e == nil && len(b) > 0 && (b[0] == 3 || b[0] == 7)
}

func windowsInstall(g *globals, ctx context.Context, user bool, flags []string, keep bool) (*localInstall, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(filepath.Base(exe), "nemo.exe") {
		return nil, errors.New("install from a file named nemo.exe")
	}
	account, err := ownService()
	if err != nil {
		return nil, err
	}
	exists, err := account.exists()
	if err != nil {
		return nil, err
	}
	if user && exists {
		return nil, errors.New("remove the Windows service before enabling sign-in startup")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	if !user {
		return account.install(g, ctx, k, exe, flags, keep, exists)
	}
	r, err := registerSignIn(k, exe, flags, keep)
	if err != nil {
		return nil, err
	}
	if signInDisabled() {
		r.Notes = append(r.Notes, "Windows has disabled this entry in Startup Apps.")
	}
	if !g.serverAnswers(ctx) {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		start := exec.CommandContext(cctx, exe, append([]string{"server", "start"}, r.Flags...)...)
		if err := start.Run(); err != nil {
			return r, fmt.Errorf("registered sign-in, but starting the server failed: %w", err)
		}
	}
	r.Running = g.serverAnswers(ctx)
	return r, nil
}

func windowsUninstall(g *globals, asJSON bool) error {
	account, err := ownService()
	if err != nil {
		return err
	}
	exists, err := account.exists()
	if err != nil {
		return err
	}
	if exists {
		if err = account.uninstall(); err != nil {
			return err
		}
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		err = removeSignIn(k)
	}
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if asJSON {
		return printJSON(g.stdout, map[string]any{"service_removed": exists, "sign_in": false})
	}
	fmt.Fprintln(g.stdout, "Windows startup removed for this account.")
	return nil
}
