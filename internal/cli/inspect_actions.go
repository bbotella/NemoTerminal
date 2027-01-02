// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

type inspectAPI struct {
	hostLabel string
	Methods   map[string]struct {
		Description string
		Actions     []struct{ Name, Title, Category string }
	}
	Events map[string]json.RawMessage
	Keys   []struct{ Key, Action string }
}

type inspectShortcuts struct {
	Actions []struct {
		Action, Method, Title string
		Checked, Disabled     bool
		DisabledReason        string `json:"disabled_reason"`
		Keys                  []string
	}
}

// Active shortcuts are already in the order in which the block shows
// them. Include inactive actions with their defaults so the user can see
// why two actions can share a key. A static API is useful even offline.
func (api inspectAPI) printActions(w io.Writer, creator string, names []string, live *inspectShortcuts) {
	defaults := map[string][]string{}
	for _, k := range api.Keys {
		defaults[k.Action] = append(defaults[k.Action], k.Key)
	}
	seen := map[string]bool{}
	var rows [][]string
	add := func(name, title string, keys []string, state string) {
		if seen[name] {
			return
		}
		seen[name] = true
		full := name
		if !strings.HasPrefix(name, creator+".") {
			full = creator + "." + name
		}
		row := []string{title, strings.Join(keys, ", "), full}
		if live != nil {
			row = append(row, state)
		}
		rows = append(rows, row)
	}
	if live != nil {
		for _, act := range live.Actions {
			state := ""
			if act.Disabled || act.DisabledReason != "" {
				state = "disabled"
			} else if act.Checked {
				state = "on"
			}
			add(act.Action, act.Title, act.Keys, state)
		}
	}
	type action struct{ name, title, category string }
	var missing []action
	for _, n := range names {
		for _, a := range api.Methods[n].Actions {
			if !seen[a.Name] {
				missing = append(missing, action{a.Name, a.Title, a.Category})
			}
		}
	}
	sort.SliceStable(missing, func(i, j int) bool {
		a, b := missing[i], missing[j]
		if a.category != b.category {
			return a.category < b.category
		}
		return a.title < b.title
	})
	category := ""
	for _, a := range missing {
		title := a.title
		if a.category != "" && live == nil {
			if category != a.category {
				category = a.category
				rows = append(rows, []string{category, "", ""})
			}
			title = "  " + title
		}
		add(a.name, title, defaults[a.name], "does not apply now")
	}
	if len(rows) == 0 {
		return
	}
	header := "ACTION\tKEYS\tNAME"
	if live != nil {
		header += "\tSTATE"
	}
	table(w, header, rows)
	fmt.Fprintln(w)
}
