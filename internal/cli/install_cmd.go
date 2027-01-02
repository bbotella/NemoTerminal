// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// nemo server install / uninstall (spec/features/019-remote-hosts,
// SRV-INSTALL-*): a systemd user service on Linux, here or over ssh.

const (
	unitName   = "nemo.service"
	unitMarker = `# Written by "nemo server install"; "nemo server uninstall" removes it.`
	flagsMark  = "# nemo-flags: "
)

// ---- the unit -----------------------------------------------------------------

// systemdQuote quotes one ExecStart argument.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

func unitText(bin string, flags []string) string {
	fj, _ := json.Marshal(flags)
	args := []string{systemdQuote(bin), `"server"`, `"run"`}
	for _, f := range flags {
		args = append(args, systemdQuote(f))
	}
	return unitMarker + "\n" + flagsMark + string(fj) + `
[Unit]
Description=nemo terminal server

[Service]
ExecStart=` + strings.Join(args, " ") + `
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`
}

// unitFlags reads back the server flags a unit was written with.
func unitFlags(text string) []string {
	for _, l := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(l, flagsMark); ok {
			var f []string
			if json.Unmarshal([]byte(rest), &f) == nil {
				return f
			}
		}
	}
	return nil
}

func unitPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", unitName)
}

// ---- running programs -------------------------------------------------------

func runQuiet(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 200 * time.Millisecond
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err != nil {
		if s := strings.TrimSpace(out.String()); s != "" {
			err = fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), lastOf(s))
		} else {
			err = fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
	}
	return strings.TrimSpace(out.String()), err
}

func lastOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// systemdUser reports whether this account has a systemd user manager.
func systemdUser() error {
	unsupported := `nemo server install, which starts the server at boot, works only on Linux with systemd so far; "nemo server start" runs one until the machine restarts`
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New(unsupported)
	}
	if _, err := runQuiet(5*time.Second, "systemctl", "--user", "show-environment"); err != nil {
		return fmt.Errorf("%s (systemd's user manager does not answer: %v)", unsupported, err)
	}
	return nil
}

// ---- local install ------------------------------------------------------------

type localInstall struct {
	Unit    string   `json:"unit"`
	Status  string   `json:"unit_status"` // written or current
	Flags   []string `json:"flags"`
	AtBoot  bool     `json:"at_boot"`
	Linger  string   `json:"linger"` // enabled, failed or skipped
	Running bool     `json:"running"`
	Notes   []string `json:"notes,omitempty"`
}

func (g *globals) installLocal(ctx context.Context, user bool, flags []string, keep bool) (*localInstall, error) {
	if err := systemdUser(); err != nil {
		return nil, err
	}
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if b, err := filepath.EvalSymlinks(bin); err == nil {
		bin = b
	}
	r := &localInstall{Unit: unitPath(), AtBoot: !user, Linger: "skipped"}
	old, err := os.ReadFile(r.Unit)
	switch {
	case err == nil && !bytes.HasPrefix(old, []byte(unitMarker)):
		return nil, fmt.Errorf("%s was not written by nemo server install, so it is left alone; nothing was changed", r.Unit)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	for _, f := range flags {
		if strings.ContainsAny(f, "\n\r") {
			return nil, exitErr(exitUsage, fmt.Errorf("a server flag cannot hold a line break: %q", f))
		}
	}
	if keep {
		flags = unitFlags(string(old))
	}
	if flags == nil {
		flags = []string{}
	}
	r.Flags = flags
	want := unitText(bin, flags)
	r.Status = "current"
	if string(old) != want {
		r.Status = "written"
		if err := os.MkdirAll(filepath.Dir(r.Unit), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(r.Unit, []byte(want), 0o644); err != nil {
			return nil, err
		}
	}
	if _, err := runQuiet(30*time.Second, "systemctl", "--user", "daemon-reload"); err != nil {
		return nil, err
	}
	active, _ := runQuiet(5*time.Second, "systemctl", "--user", "is-active", unitName)
	running := g.serverAnswers(ctx)
	switch {
	case !running:
		if _, err := runQuiet(30*time.Second, "systemctl", "--user", "enable", "--now", unitName); err != nil {
			return nil, err
		}
	default:
		if _, err := runQuiet(30*time.Second, "systemctl", "--user", "enable", unitName); err != nil {
			return nil, err
		}
		if active == "active" && r.Status == "written" {
			r.Notes = append(r.Notes, "the running server keeps its old settings until \"systemctl --user restart nemo.service\", which ends every session")
		} else if active != "active" {
			r.Notes = append(r.Notes, "a server started outside systemd is running; nemo.service takes over once it stops (\"nemo server stop\" ends every session)")
		}
	}
	if !user {
		if _, err := runQuiet(10*time.Second, "loginctl", "enable-linger"); err != nil {
			r.Linger = "failed"
			r.Notes = append(r.Notes, fmt.Sprintf("lingering could not be turned on (%v), so the server starts when you log in rather than at boot", err))
		} else {
			r.Linger = "enabled"
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for !r.Running && time.Now().Before(deadline) {
		if r.Running = g.serverAnswers(ctx); !r.Running {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if !r.Running {
		return r, fmt.Errorf("systemd was asked to start %s, but no server answers; \"journalctl --user -u nemo\" shows why", unitName)
	}
	return r, nil
}

// serverAnswers reports whether this machine's own server answers.
func (g *globals) serverAnswers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := clientcore.Dial(ctx, defaultEndpoint(), clientcore.DefaultClientInfo(Version))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func printLocalInstall(w io.Writer, r *localInstall) {
	if r.Status == "written" {
		fmt.Fprintf(w, "wrote %s\n", r.Unit)
	} else {
		fmt.Fprintf(w, "%s is already current\n", r.Unit)
	}
	if r.AtBoot && r.Linger == "enabled" {
		fmt.Fprintln(w, "enabled nemo.service and lingering: the server starts at boot and keeps running when you log out")
	} else {
		fmt.Fprintln(w, "enabled nemo.service: the server comes up with your first login and goes down after your last")
	}
	for _, n := range r.Notes {
		fmt.Fprintln(w, "note: "+n)
	}
	fmt.Fprintln(w, "Server installed and running.")
}

// ---- over ssh -------------------------------------------------------------------

type sshTarget struct {
	dest    string // as given: ssh://[USER@]HOST[:PORT]
	display string // [USER@]HOST
	host    string
	yes     bool
	in      *bufio.Reader
	stderr  io.Writer
}

func parseSSHTarget(s string) (*sshTarget, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, exitErr(exitUsage, fmt.Errorf("%q is not an ssh://[USER@]HOST[:PORT] address", s))
	}
	if _, has := u.User.Password(); has {
		return nil, exitErr(exitUsage, fmt.Errorf("%q holds a password; ssh asks for one itself", s))
	}
	t := &sshTarget{dest: strings.TrimSuffix(s, "/"), host: u.Hostname(), display: u.Host}
	if u.User != nil {
		t.display = u.User.Username() + "@" + u.Host
	}
	return t, nil
}

func (t *sshTarget) args(remote string) []string {
	return []string{"-T", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=5", "-o", "BatchMode=yes", "--", t.dest, remote}
}

// run shows a remote command, asks unless --yes or ask is false, and runs
// it with stdin from file (when given) and its output on out and stderr.
func (t *sshTarget) run(remote, file string, ask bool, out io.Writer) error {
	line := "+ ssh " + t.display + " " + remote
	if file != "" {
		line += " < " + file
	}
	fmt.Fprintln(t.stderr, line)
	if ask && !t.yes {
		fmt.Fprint(t.stderr, "Run it? [y/N] ")
		ans, _ := t.in.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			return exitErr(1, fmt.Errorf("stopped; nothing more was changed on %s", t.display))
		}
	}
	cmd := exec.Command("ssh", t.args(remote)...)
	cmd.Stdout, cmd.Stderr = out, t.stderr
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		cmd.Stdin = f
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ssh %s: %w", t.display, err)
	}
	return nil
}

type farFacts struct{ os, arch, nemo, systemctl string }

const factsScript = `sh -c 'printf "os=%s\n" "$(uname -s)"; printf "arch=%s\n" "$(uname -m)"; ` +
	`printf "systemctl=%s\n" "$(command -v systemctl)"; u="$HOME/.local/bin/nemo"; ` +
	`if [ -x "$u" ]; then printf "nemo=%s\n" "$u"; else printf "nemo=%s\n" "$(command -v nemo)"; fi; true'`

func (t *sshTarget) facts() (*farFacts, error) {
	var out bytes.Buffer
	if err := t.run(factsScript, "", false, &out); err != nil {
		return nil, err
	}
	f := &farFacts{}
	for _, l := range strings.Split(out.String(), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		switch k {
		case "os":
			f.os = v
		case "arch":
			f.arch = v
		case "nemo":
			f.nemo = v
		case "systemctl":
			f.systemctl = v
		}
	}
	return f, nil
}

// goArch maps `uname -m` to Go's name for the architecture.
func goArch(m string) string {
	switch m {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "i386", "i486", "i586", "i686":
		return "386"
	case "armv6l", "armv7l":
		return "arm"
	}
	return m
}

const remoteBin = `"$HOME/.local/bin/nemo"`

// remoteStage runs entirely on the destination. A binary may be for
// the right CPU but rely on a dynamic loader unavailable on that host.
// Keep it off PATH until it passes the same-build check.
func remoteStage(version string) string {
	const script = `set -eu; umask 077; dir="$HOME/.local/bin"; mkdir -p "$dir"; ` +
		`tmp=$(mktemp "$HOME/.local/bin/.nemo.new.XXXXXXXX"); trap 'rm -f -- "$tmp"' EXIT; ` +
		`cat > "$tmp"; chmod 700 "$tmp"; ` +
		`if ! got=$("$tmp" version); then echo "Cannot run this build. On NixOS use the static Linux archive for this CPU with --binary. Existing installation unchanged." >&2; exit 1; fi; ` +
		`got=$(printf '%s\n' "$got" | sed '/^built: /d'); want=$(printf '%s\n' "$@"); ` +
		`if [ "$got" != "$want" ]; then echo "Different nemo version, commit or API revision. Supply the matching build with --binary. Existing installation unchanged." >&2; exit 1; fi; ` +
		`test ! -d "$dir/nemo"; chmod 755 "$tmp"; mv -f "$tmp" "$dir/nemo"; ` +
		`if [ ! -e "$dir/nemo-open" ] && [ ! -L "$dir/nemo-open" ]; then ln -s nemo "$dir/nemo-open" || true; fi`
	cmd := "sh -c " + clientShellQuote(script) + " nemo-install"
	for _, line := range strings.Split(version, "\n") {
		cmd += " " + clientShellQuote(line)
	}
	return cmd
}

type remoteInstall struct {
	Destination string          `json:"destination"`
	Binary      string          `json:"binary"`
	Version     string          `json:"version"`
	Label       string          `json:"label"`
	HostAdded   bool            `json:"host_added"`
	Server      json.RawMessage `json:"server,omitempty"`
}

func (g *globals) installRemote(cmd *cobra.Command, t *sshTarget, binary, label string, user, asJSON bool, flags []string, keep bool) error {
	f, err := t.facts()
	if err != nil {
		return err
	}
	if f.os != "Linux" {
		return fmt.Errorf("%s runs %s. Setting up a nemo server over ssh works only on Linux so far. Nothing was changed", t.display, f.os)
	}
	if f.systemctl == "" {
		return fmt.Errorf("%s has no systemctl. Setting up a nemo server over ssh needs systemd; there, \"nemo server start\" runs one until the machine restarts. Nothing was changed", t.display)
	}
	want := "linux/" + goArch(f.arch)
	if binary == "" {
		if here := runtime.GOOS + "/" + runtime.GOARCH; here != want {
			return exitErr(exitUsage, fmt.Errorf("this nemo is built for %s and %s needs %s; build one with \"GOOS=linux GOARCH=%s go build -o nemo-%s ./cmd/nemo\" and pass it with --binary. Nothing was changed",
				here, t.display, want, goArch(f.arch), strings.ReplaceAll(want, "/", "-")))
		}
		if binary, err = os.Executable(); err != nil {
			return err
		}
	}
	if _, err := os.Stat(binary); err != nil {
		return exitErr(exitUsage, err)
	}
	if err := t.run(remoteStage(versionText()), binary, true, io.Discard); err != nil {
		return fmt.Errorf("installing %s on %s for %s: %w", binary, t.display, want, err)
	}
	remote := remoteBin + " server install"
	if user {
		remote += " --user"
	}
	if asJSON {
		remote += " --json"
	}
	if !keep {
		remote += " --"
		for _, fl := range flags {
			remote += " " + clientShellQuote(fl)
		}
	}
	var serverOut bytes.Buffer
	out := io.Writer(g.stdout)
	if asJSON {
		out = &serverOut
	}
	if err := t.run(remote, "", true, out); err != nil {
		return err
	}
	res := remoteInstall{Destination: t.dest, Binary: binary, Version: strings.SplitN(versionText(), "\n", 2)[0], Label: label}
	if asJSON {
		res.Server = json.RawMessage(bytes.TrimSpace(serverOut.Bytes()))
	}
	added, note := g.addInstalledHost(cmd.Context(), label, t.dest)
	res.HostAdded = added
	if asJSON {
		return printJSON(g.stdout, res)
	}
	fmt.Fprintln(g.stdout, note)
	fmt.Fprintf(g.stdout, "nemo server is installed on %s; reach it with: nemo -S %s ls\n", t.display, label)
	return nil
}

// addInstalledHost puts the machine in your hosts under label.
func (g *globals) addInstalledHost(ctx context.Context, label, ep string) (bool, string) {
	ctx, cancel := g.ctx(ctx)
	defer cancel()
	c, _, err := g.dialHome(ctx)
	if err != nil {
		return false, fmt.Sprintf("note: your home server could not be reached (%v); add the host with: nemo hosts add %s %s", err, label, ep)
	}
	defer c.Close()
	l, err := fetchHosts(ctx, c)
	if err != nil {
		return false, fmt.Sprintf("note: %v; add the host with: nemo hosts add %s %s", err, label, ep)
	}
	if h := l.find(label); h != nil {
		for _, e := range h.Eps {
			if e == ep {
				return false, fmt.Sprintf("%s is already in your hosts", h.Label)
			}
		}
		return false, fmt.Sprintf("note: a host named %q already exists with other endpoints and was left alone; add this one with: nemo hosts edit %s --endpoint %s", h.Label, h.Label, ep)
	}
	if _, err := c.CallRaw(ctx, "hosts.put", map[string]any{"host": newHostRecord(label, []string{ep}, "")}); err != nil {
		return false, fmt.Sprintf("note: adding the host failed (%v); add it with: nemo hosts add %s %s", err, label, ep)
	}
	return true, fmt.Sprintf("added %s to your hosts", label)
}

func clientShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// versionText is `nemo version` without the build time, which differs
// between builds of one commit.
func versionText() string {
	var b bytes.Buffer
	printVersion(&b)
	return sameBuild(b.String())
}

func sameBuild(s string) string {
	var keep []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if !strings.HasPrefix(l, "built: ") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// ---- commands -------------------------------------------------------------------

var platformInstall func(*globals, context.Context, bool, []string, bool) (*localInstall, error)
var platformUninstall func(*globals, bool) error

func newServerInstallCmd(g *globals) *cobra.Command {
	var user, asJSON, yes bool
	var label, binary string
	c := &cobra.Command{
		Use:   "install [ssh://[USER@]HOST[:PORT]] [-- SERVER-FLAG...]",
		Short: "Have systemd start the server at boot, here or on a Linux machine over ssh",
		Long: `On Linux with systemd, write a user unit, nemo.service, that runs "nemo server run", enable it and
turn on lingering, so that the server starts at boot and outlives your logins; no root is needed.
With --user it is tied to your logins instead: up with the first, down after the last. Flags after --
are given to the server each time it starts; leave out -- to keep the ones already set, or give
-- alone to drop them. Running install again is safe. A server already running is not restarted.

With an ssh:// address, set up the same on that machine instead: nemo copies itself (or the build
given by --binary, which must be this same version, built for the far machine) to ~/.local/bin
there, runs "nemo server install" with it, and adds the machine to your hosts. Every command is
shown before it runs and waits for a yes, unless --yes.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			pos, flags, keep := args, []string(nil), true
			if n := cmd.ArgsLenAtDash(); n >= 0 {
				pos, flags, keep = args[:n], args[n:], false
			}
			if len(pos) > 1 {
				return exitErr(exitUsage, fmt.Errorf("expected at most one ssh:// address, got %d", len(pos)))
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if len(pos) == 0 {
				for name, set := range map[string]bool{"--label": cmd.Flags().Changed("label"), "--binary": binary != "", "--yes": yes} {
					if set {
						return exitErr(exitUsage, fmt.Errorf("%s goes with an ssh:// address", name))
					}
				}
				if platformInstall != nil {
					r, e := platformInstall(g, ctx, user, flags, keep)
					if e != nil {
						return e
					}
					if asJSON {
						return printJSON(g.stdout, r)
					}
					fmt.Fprintf(g.stdout, "%s (%s)\n", r.Unit, r.Status)
					for _, note := range r.Notes {
						fmt.Fprintln(g.stdout, note)
					}
					return nil
				}
				r, err := g.installLocal(ctx, user, flags, keep)
				if r != nil {
					if asJSON {
						if perr := printJSON(g.stdout, r); perr != nil {
							return perr
						}
					} else if err == nil {
						printLocalInstall(g.stdout, r)
					}
				}
				return err
			}
			t, err := parseSSHTarget(pos[0])
			if err != nil {
				return err
			}
			t.yes, t.in, t.stderr = yes, bufio.NewReader(cmd.InOrStdin()), g.stderr
			if label == "" {
				label = t.host
			}
			return g.installRemote(cmd, t, binary, label, user, asJSON, flags, keep)
		},
	}
	f := c.Flags()
	f.BoolVar(&user, "user", false, "tie the server to your logins: up at the first, down after the last (no lingering)")
	f.BoolVar(&asJSON, "json", false, "print what was done as JSON")
	f.StringVar(&label, "label", "", "over ssh, the `LABEL` the machine gets in your hosts (default its host name)")
	f.StringVar(&binary, "binary", "", "over ssh, copy this nemo `FILE` (this version, built for the far machine) instead of this one")
	f.BoolVar(&yes, "yes", false, "over ssh, run every command without asking")
	return c
}

func newServerUninstallCmd(g *globals) *cobra.Command {
	var user, asJSON, yes bool
	c := &cobra.Command{
		Use:   "uninstall [ssh://[USER@]HOST[:PORT]]",
		Short: "Undo nemo server install",
		Long: `Stop and disable nemo.service and delete the unit nemo server install wrote; stopping the server
ends every session. A unit nemo did not write is left alone. Lingering stays on, since other
services may rely on it: "loginctl disable-linger" turns it off. --user changes nothing here; it
exists so a command line that installed can uninstall.

With an ssh:// address, the far machine's own nemo does the undoing, once you say yes (or --yes).
The nemo copied there and the machine's entry in your hosts both stay.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = user
			if len(args) == 0 {
				if platformUninstall != nil {
					return platformUninstall(g, asJSON)
				}
				return g.uninstallLocal(asJSON)
			}
			t, err := parseSSHTarget(args[0])
			if err != nil {
				return err
			}
			t.yes, t.in, t.stderr = yes, bufio.NewReader(cmd.InOrStdin()), g.stderr
			fa, err := t.facts()
			if err != nil {
				return err
			}
			if fa.nemo == "" {
				return fmt.Errorf("%s has no nemo, so nemo server install never ran there; nothing was changed", t.display)
			}
			remote := clientShellQuote(fa.nemo) + " server uninstall"
			if asJSON {
				remote += " --json"
			}
			if err := t.run(remote, "", true, g.stdout); err != nil {
				return err
			}
			if !asJSON {
				fmt.Fprintf(g.stdout, "%[2]s keeps %[1]s, and your host list keeps its entry for it (\"nemo hosts remove LABEL\" drops that)\n", fa.nemo, t.display)
			}
			return nil
		},
	}
	f := c.Flags()
	f.BoolVar(&user, "user", false, "undo an install --user (the same as without it)")
	f.BoolVar(&asJSON, "json", false, "print what was done as JSON")
	f.BoolVar(&yes, "yes", false, "over ssh, run the command without asking")
	return c
}

func (g *globals) uninstallLocal(asJSON bool) error {
	p := unitPath()
	old, err := os.ReadFile(p)
	res := map[string]any{"unit": p, "removed": false}
	switch {
	case errors.Is(err, os.ErrNotExist):
		if asJSON {
			return printJSON(g.stdout, res)
		}
		fmt.Fprintf(g.stdout, "nothing to undo: %s does not exist\n", p)
		return nil
	case err != nil:
		return err
	case !bytes.HasPrefix(old, []byte(unitMarker)):
		return fmt.Errorf("%s was not written by nemo server install, so it is left alone; nothing was changed", p)
	}
	if err := systemdUser(); err != nil {
		return err
	}
	if _, err := runQuiet(60*time.Second, "systemctl", "--user", "disable", "--now", unitName); err != nil {
		return err
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	if _, err := runQuiet(30*time.Second, "systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	res["removed"] = true
	if asJSON {
		return printJSON(g.stdout, res)
	}
	fmt.Fprintf(g.stdout, "stopped and disabled %s, and removed %s\n", unitName, p)
	fmt.Fprintln(g.stdout, `lingering stays on; "loginctl disable-linger" turns it off`)
	return nil
}
