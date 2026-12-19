// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/tui"
	tuiconfig "github.com/bbotella/NemoTerminal/internal/tui/config"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// templates are the templates this machine sees on the server: client.lua's
// over the server's (TUI-TPL-001).
func templates(ctx context.Context, c *clientcore.Conn) ([]clientcore.Template, error) {
	var mine []clientcore.Template
	if p := clientConfigPath(); p != "" {
		cfg, err := tuiconfig.Load(p)
		if err != nil {
			return nil, err
		}
		mine = cfg.Templates
	}
	theirs, err := tui.ServerTemplates(ctx, c)
	if err != nil {
		return nil, err
	}
	return clientcore.MergeTemplates(mine, theirs), nil
}

// newFromTemplate is nemo new --template (TUI-TPL-002).
func newFromTemplate(ctx context.Context, w io.Writer, c *clientcore.Conn, name string, kvs []string, label string, asJSON bool) error {
	given := map[string]string{}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return exitErr(exitUsage, fmt.Errorf("--arg %q must be written KEY=VALUE", kv))
		}
		given[k] = v
	}
	all, err := templates(ctx, c)
	if err != nil {
		return err
	}
	t, ok := clientcore.FindTemplate(all, name)
	if !ok {
		var names []string
		for _, t := range all {
			names = append(names, t.Name)
		}
		if len(names) == 0 {
			return fmt.Errorf("no template %q: neither client.lua nor the server declares any", name)
		}
		return fmt.Errorf("no template %q (there are: %s)", name, strings.Join(names, ", "))
	}
	if m := t.Missing(given); len(m) > 0 {
		return exitErr(exitUsage, fmt.Errorf("template %q needs the argument %s: give it with --arg %s=VALUE", name, m[0].Name, m[0].Name))
	}
	e, err := t.Expand(given)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	sid, err := clientcore.CreateSession(ctx, c, e, label)
	if err != nil {
		return err
	}
	if asJSON {
		b, _ := json.Marshal(map[string]string{"session_id": sid})
		return printRaw(w, b)
	}
	fmt.Fprintln(w, sid)
	return nil
}
