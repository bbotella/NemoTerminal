// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/internal/resume/rules"
	"github.com/bbotella/NemoTerminal/internal/tui"
	tuiconfig "github.com/bbotella/NemoTerminal/internal/tui/config"
	tuiplugin "github.com/bbotella/NemoTerminal/internal/tui/plugin"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// errConfig ends config commands whose report includes an error.
var errConfig = errors.New("the configuration has errors")

func newConfigCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Work with nemo's config file"}
	cmd.AddCommand(newConfigCheckCmd(g), newConfigReloadCmd(g), newConfigClientCmd())
	return cmd
}

// clientConfigPath is where the terminal UI's client.lua is
// (TUI-CFG-001).
func clientConfigPath() string {
	home, _ := os.UserHomeDir()
	return tuiconfig.DefaultPath(os.Getenv, home)
}

// checkClientConfig loads client.lua, as the terminal UI would, and
// reports it (TUI-CFG-003).
func checkClientConfig(w io.Writer, p string, asJSON bool) error {
	c, err := tuiconfig.Load(p)
	// The client plugins next to it, loaded with no server (TUI-PLUG-004).
	pm := tuiplugin.Load(filepath.Join(filepath.Dir(p), "plugins"), nil, clientCheckHost{})
	plugins := pm.States()
	pm.Close()
	var ps []nlua.Plugin
	pluginErr := false
	for _, s := range plugins {
		ps = append(ps, nlua.Plugin{Name: s.Name, Version: s.Version, Dir: s.Dir, Disabled: s.Disabled, Err: s.Err})
		pluginErr = pluginErr || s.Err != ""
	}
	if asJSON {
		out := struct {
			Path     string        `json:"path"`
			Exists   bool          `json:"exists"`
			Bindings int           `json:"bindings"`
			Removals int           `json:"removals"`
			Printed  []string      `json:"printed,omitempty"`
			Error    string        `json:"error,omitempty"`
			Plugins  []nlua.Plugin `json:"plugins,omitempty"`
		}{Path: p, Plugins: ps}
		if err != nil {
			out.Error = err.Error()
		} else {
			out.Exists, out.Bindings, out.Removals, out.Printed = c.Exists, len(c.Bindings), len(c.Removals), c.Printed
		}
		if perr := printJSON(w, out); perr != nil {
			return perr
		}
	} else if err != nil {
		fmt.Fprintf(w, "path: %s\nerror: %v\n", p, err)
	} else {
		fmt.Fprintf(w, "path: %s\nexists: %s\nbindings: %d\nremovals: %d\n", p, yesNo(c.Exists), len(c.Bindings), len(c.Removals))
		for _, s := range c.Printed {
			// Quoted, so control bytes in it cannot reach the terminal.
			fmt.Fprintf(w, "print: %s\n", strings.Trim(strconv.Quote(s), "\""))
		}
		writePlugins(w, ps)
	}
	if err != nil || pluginErr {
		return errConfig
	}
	return nil
}

// clientCheckHost is the UI as config check stands in for it: no server, no
// screen.
type clientCheckHost struct{}

func (clientCheckHost) Call(context.Context, string, any, any) error {
	return errors.New("config check runs plugins without a server")
}
func (clientCheckHost) Run(context.Context, string, json.RawMessage) error {
	return errors.New("config check runs plugins without a UI")
}
func (clientCheckHost) Notify(string)                                     {}
func (clientCheckHost) Changed()                                          {}
func (clientCheckHost) Context() tuiplugin.Context                        { return tuiplugin.Context{} }
func (clientCheckHost) Pick(_ string, _ []tuiplugin.Item, done func(int)) { done(-1) }

// newConfigClientCmd writes a client.lua listing every setting with its
// default, commented out (TUI-CFG-001).
func newConfigClientCmd() *cobra.Command {
	var toStdout, force bool
	c := &cobra.Command{
		Use:   "client [PATH]",
		Short: "Write a client.lua for the terminal UI, every setting commented out",
		Long: `Write the terminal UI's configuration file, client.lua, listing every
setting, colour, text format and default key binding with its default
value, each commented out. Without PATH it goes where nemo attach reads it
($NEMO_CONFIG_DIR, else $XDG_CONFIG_HOME/nemo, else ~/.config/nemo). An
existing file is kept unless --force is given.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := tui.ConfigTemplate()
			if toStdout {
				_, err := io.WriteString(cmd.OutOrStdout(), text)
				return err
			}
			p := clientConfigPath()
			if len(args) == 1 {
				p = args[0]
			}
			if _, err := os.Stat(p); err == nil && !force {
				return fmt.Errorf("%s exists; --force replaces it, --print writes the template to stdout", p)
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", p)
			return nil
		},
	}
	c.Flags().BoolVar(&toStdout, "print", false, "write the template to stdout instead")
	c.Flags().BoolVar(&force, "force", false, "replace an existing file")
	return c
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func printDiagnostics(w io.Writer, ds []nlua.Diagnostic) {
	for _, d := range ds {
		fmt.Fprintln(w, d.String())
	}
}

// newConfigCheckCmd loads a config file locally and reports what it found
// (CFG-CLI-001).
func newConfigCheckCmd(g *globals) *cobra.Command {
	var asJSON, client bool
	c := &cobra.Command{
		Use:   "check [PATH]",
		Short: "Parse a config file locally and summarise what it defines",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if client {
				p := clientConfigPath()
				if len(args) == 1 {
					p = args[0]
				}
				return checkClientConfig(cmd.OutOrStdout(), p, asJSON)
			}
			p := defaultConfigPath()
			if len(args) == 1 {
				p = args[0]
			}
			if abs, err := absPath(p); err == nil {
				p = abs
			}
			w := cmd.OutOrStdout()
			cfg := nlua.LoadConfig(p, nlua.LoadOptions{Stdout: w, CheckSetting: checkResumeSetting, HasEngine: vt.Available,
				PluginsDir: filepath.Join(filepath.Dir(p), "plugins")})
			defer cfg.Close()
			// The resume rules the file makes (RESUME-RULE-065); their
			// warnings join the file's diagnostics.
			applied := rules.Apply(resumeSettings(cfg.Settings))
			diags := append(append([]nlua.Diagnostic{}, cfg.Diagnostics...), settingWarnings(applied.Warnings)...)
			if asJSON {
				settings := append(otherSettings(cfg.Settings), applied.Settings...)
				if settings == nil {
					settings = []rules.SettingReport{}
				}
				removed := applied.Removed
				if removed == nil {
					removed = []rules.Removal{}
				}
				omitted := applied.Omitted
				if omitted == nil {
					omitted = []rules.Omitted{}
				}
				out := struct {
					Path               string                `json:"path"`
					Exists             bool                  `json:"exists"`
					Bindings           int                   `json:"bindings"`
					Removals           int                   `json:"removals"`
					Modes              int                   `json:"modes"`
					Actions            []nlua.KeymapAction   `json:"actions"`
					Settings           []rules.SettingReport `json:"settings"`
					RemovedSettings    []rules.Removal       `json:"removed_settings"`
					SettingsIncomplete bool                  `json:"settings_incomplete"`
					ResumeRules        []rules.RuleReport    `json:"resume_rules"`
					ResumeRulesOmitted []rules.Omitted       `json:"resume_rules_omitted"`
					Plugins            []nlua.Plugin         `json:"plugins"`
					PluginsIncomplete  bool                  `json:"plugins_incomplete"`
					Diagnostics        []nlua.Diagnostic     `json:"diagnostics"`
				}{p, cfg.Exists, len(cfg.Bindings), len(cfg.Removals), len(cfg.Modes), cfg.LuaActions(), settings,
					removed, cfg.Failed, applied.Reports(), omitted, cfg.PluginList(), cfg.Failed, diags}
				if err := printJSON(w, out); err != nil {
					return err
				}
			} else {
				// settings: lists the resulting settings that are not
				// trust rules, which have a section of their own.
				plain := otherSettings(cfg.Settings)
				for _, s := range applied.Settings {
					if !strings.HasPrefix(s.Key, "resume.trust.") {
						plain = append(plain, s)
					}
				}
				fmt.Fprintf(w, "path: %s\nexists: %s\nbindings: %d\nremovals: %d\nmodes: %d\nactions: %d\nsettings: %d\n",
					p, yesNo(cfg.Exists), len(cfg.Bindings), len(cfg.Removals), len(cfg.Modes), len(cfg.Actions), len(plain))
				for _, s := range plain {
					v, _ := nlua.MarshalJSON(s.Value, false)
					fmt.Fprintf(w, "  %s = %s (%s)\n", s.Key, v, s.Source)
				}
				if cfg.Failed {
					fmt.Fprintln(w, "  An error stopped the file early: settings after it were never made.")
				}
				applied.WriteText(w, cfg.Failed)
				if ps := cfg.PluginList(); len(ps) > 0 {
					writePlugins(w, ps)
				} else {
					fmt.Fprintln(w, "plugins: 0")
				}
				printDiagnostics(w, diags)
			}
			if nlua.HasErrors(diags) {
				return errConfig
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "output the result as JSON")
	c.Flags().BoolVar(&client, "client", false, "check the terminal UI's client.lua instead of init.lua")
	return c
}

// newConfigReloadCmd makes the server read its config again (CFG-CLI-002).
func newConfigReloadCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "reload",
		Short: "Have the running server reload init.lua",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "server.config_reload", map[string]any{}) // CLI-FOCUS-001
				if err != nil {
					return err
				}
				var out struct {
					Generation  int               `json:"generation"`
					Diagnostics []nlua.Diagnostic `json:"diagnostics"`
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				w := cmd.OutOrStdout()
				if asJSON {
					if err := printRaw(w, raw); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(w, "generation: %d\n", out.Generation)
					printDiagnostics(w, out.Diagnostics)
				}
				if nlua.HasErrors(out.Diagnostics) {
					return errConfig
				}
				return nil
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "output the result as JSON")
	return c
}

// keymapReplyFull is the client.keymap reply.
type keymapReplyFull struct {
	Bindings    []nlua.KeymapBinding `json:"bindings"`
	Diagnostics []nlua.Diagnostic    `json:"diagnostics"`
	Actions     []nlua.KeymapAction  `json:"actions"`
	Modes       []nlua.KeymapMode    `json:"modes"`
	Config      struct {
		Path       string `json:"path"`
		Exists     bool   `json:"exists"`
		Generation int    `json:"generation"`
		InstanceID string `json:"instance_id"`
		Hash       string `json:"hash"`
	} `json:"config"`
}

// newKeymapCmd shows the keymap the server resolves (CFG-CLI-003).
func newKeymapCmd(g *globals) *cobra.Command {
	var request string
	var asJSON bool
	c := &cobra.Command{
		Use:   "keymap",
		Short: "Show what each key does",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req any = map[string]any{}
			if request != "" {
				var b []byte
				var err error
				if request == "-" {
					b, err = io.ReadAll(cmd.InOrStdin())
				} else {
					b, err = os.ReadFile(request)
				}
				if err != nil {
					return err
				}
				if err := json.Unmarshal(b, &req); err != nil {
					// CFG-KEYMAP-005: exit 1, naming the file (or "-").
					return fmt.Errorf("decoding the request: %s is not valid JSON", request)
				}
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "client.keymap", req)
				if err != nil {
					return err
				}
				var km keymapReplyFull
				if err := json.Unmarshal(raw, &km); err != nil {
					return err
				}
				w := cmd.OutOrStdout()
				if asJSON {
					if err := printRaw(w, raw); err != nil {
						return err
					}
				} else {
					printKeymap(w, &km)
				}
				if nlua.HasErrors(km.Diagnostics) {
					return errConfig
				}
				return nil
			})
		},
	}
	c.Flags().StringVar(&request, "request", "", `take the client.keymap request body from FILE, or stdin when FILE is "-"`)
	c.Flags().BoolVar(&asJSON, "json", false, "output the response as JSON")
	return c
}

func printKeymap(w io.Writer, km *keymapReplyFull) {
	var rows [][]string
	for _, b := range km.Bindings {
		args := "-"
		if b.Args != nil {
			if bb, err := nlua.MarshalJSON(b.Args, false); err == nil {
				args = string(bb)
			}
		}
		rows = append(rows, []string{nlua.ParsedKey{Mode: b.Mode, Keys: b.Keys}.Display(), b.Action, args, b.Source})
	}
	table(w, "KEY\tACTION\tARGS\tSOURCE", rows)
	if len(km.Modes) > 0 {
		fmt.Fprintln(w)
		rows = nil
		for _, m := range km.Modes {
			blocked := "-"
			if len(m.Blocked) > 0 {
				var ks []string
				for _, seq := range m.Blocked {
					ks = append(ks, strings.Join(seq, " "))
				}
				blocked = strings.Join(ks, ", ")
			}
			rows = append(rows, []string{m.Name, yesNo(m.Exclusive), blocked})
		}
		table(w, "MODE\tEXCLUSIVE\tBLOCKED", rows)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "config: %s (exists: %s, generation: %d)\n", km.Config.Path, yesNo(km.Config.Exists), km.Config.Generation)
	fmt.Fprintf(w, "instance: %s\n", km.Config.InstanceID)
	fmt.Fprintf(w, "hash: %s\n", km.Config.Hash)
	printDiagnostics(w, km.Diagnostics)
}

// newActionsCmd prints the action catalogue of the server, or of a client
// when one is targeted (CFG-CLI-004).
func newActionsCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "actions",
		Short: "Show which actions the server (or a chosen client) can perform",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if g.client != "" { // only -C; the env variable is not read (CLI-SKILL-017)
				return exitErr(exitTarget, errors.New("client actions are not available: nemo has no app clients yet"))
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				var km keymapReplyFull
				if err := c.Call(ctx, "client.keymap", map[string]any{"server_actions": "all"}, &km); err != nil {
					return err
				}
				w := cmd.OutOrStdout()
				if km.Actions == nil {
					km.Actions = []nlua.KeymapAction{}
				}
				if asJSON {
					return printJSON(w, map[string]any{"actions": km.Actions})
				}
				var rows [][]string
				for _, a := range km.Actions {
					var keys []string
					for _, k := range a.Keys {
						keys = append(keys, k.Key)
					}
					summary := argSummary(a.Args)
					if summary == "object" {
						summary = ""
					}
					rows = append(rows, []string{a.Name, a.Title, strings.Join(keys, ", "), summary})
				}
				table(w, "NAME\tTITLE\tKEYS\tARGS", rows)
				return nil
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "output actions as JSON")
	return c
}

// writePlugins lists the server plugins `config check` found, when there
// are any (TUI-PLUG-004).
func writePlugins(w io.Writer, ps []nlua.Plugin) {
	if len(ps) == 0 {
		return
	}
	fmt.Fprintf(w, "plugins: %d\n", len(ps))
	for _, p := range ps {
		state := "on"
		switch {
		case p.Disabled:
			state = "disabled"
		case p.Err != "":
			state = "off: " + p.Err
		}
		v := p.Version
		if v != "" {
			v = " " + v
		}
		fmt.Fprintf(w, "  %s%s: %s\n", p.Name, v, state)
	}
}
