// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// target is a resolved target (TREE-M-RESOLVE-001 result).
type target struct {
	Kind      string `json:"kind"`
	SessionID string `json:"session_id"`
	WindowID  string `json:"window_id"`
	BlockID   string `json:"block_id"`
	ClientID  string `json:"client_id"`
	Label     string `json:"label"`
	Ordinal   int    `json:"ordinal"`
	Where     string `json:"where"`
}

type resolveResult struct {
	Query      string   `json:"query"`
	Status     string   `json:"status"`
	Target     *target  `json:"target"`
	Reason     string   `json:"reason"`
	Candidates []target `json:"candidates"`
}

// failure turns an unresolved result into the CLI's target error (exit 3):
// what was looked for, the server's reason, and for an ambiguous query one
// line per candidate (CLI-TARGET-ERR-001).
func (r resolveResult) failure(kind string) error {
	msg := fmt.Sprintf("%s target %s %s", kind, queryName(r.Query), statusText(r.Status))
	if r.Reason != "" {
		msg += ": " + r.Reason
	}
	if len(r.Candidates) > 0 {
		msg += "\n" + candidateLines(r.Candidates)
	}
	return exitErr(exitTarget, errors.New(msg))
}

// candidateLines lists candidates as aligned rows: the kind (only when they
// differ), the label, the short ID and where the candidate is.
func candidateLines(cs []target) string {
	kinds := map[string]bool{}
	for _, c := range cs {
		kinds[c.Kind] = true
	}
	var rows [][]string
	for _, c := range cs {
		id := c.BlockID
		switch c.Kind {
		case "session":
			id = c.SessionID
		case "window":
			id = c.WindowID
		case "client":
			id = c.ClientID
		}
		row := []string{safe(c.Label), "…" + shortID(id), safe(c.Where)}
		if len(kinds) > 1 {
			row = append([]string{c.Kind}, row...)
		}
		rows = append(rows, row)
	}
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], len([]rune(cell)))
		}
	}
	var b strings.Builder
	for n, row := range rows {
		line := " "
		for i, cell := range row {
			line += " " + cell
			if i < len(row)-1 {
				line += strings.Repeat(" ", widths[i]-len([]rune(cell))+1)
			}
		}
		if n > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strings.TrimRight(line, " "))
	}
	return b.String()
}

func resolve(ctx context.Context, c *clientcore.Conn, kinds []string, query string, scopeSession string) (resolveResult, error) {
	req := map[string]any{"kinds": kinds, "queries": []string{query}}
	if scopeSession != "" {
		req["scope"] = map[string]string{"session": scopeSession}
	}
	var out struct {
		Results []resolveResult `json:"results"`
	}
	if err := c.Call(ctx, "target.resolve", req, &out); err != nil {
		return resolveResult{}, err
	}
	if len(out.Results) != 1 {
		return resolveResult{}, fmt.Errorf("target.resolve returned %d results", len(out.Results))
	}
	return out.Results[0], nil
}

// sessionQuery is the session to use when -s is not given: the session
// holding NEMO_BLOCK/REX_BLOCK, else NEMO_SESSION/REX_SESSION, else the only
// one (CLI targeting rules).
func sessionQuery(flag string) string {
	if flag != "" {
		return flag
	}
	if b := env("BLOCK"); b != "" {
		return b
	}
	return env("SESSION")
}

// resolveSession returns the session ID for -s.
func resolveSession(ctx context.Context, c *clientcore.Conn, flag string) (string, error) {
	q := sessionQuery(flag)
	r, err := resolve(ctx, c, []string{"session"}, q, "")
	if err != nil {
		return "", err
	}
	if q != "" && r.Status == "not_found" {
		// A block ID names the session that holds it.
		if r2, err := resolve(ctx, c, []string{"block"}, q, ""); err == nil && r2.Status == "resolved" {
			return r2.Target.SessionID, nil
		}
	}
	if r.Status != "resolved" {
		return "", r.failure("session")
	}
	return r.Target.SessionID, nil
}

// resolveBlock returns the session and block for -s/-b. An empty block query
// means the caller's own block (NEMO_BLOCK/REX_BLOCK) or the focused block.
func resolveBlock(ctx context.Context, c *clientcore.Conn, sessFlag, blockFlag string) (*target, error) {
	q := blockFlag
	if q == "" && sessFlag == "" {
		q = env("BLOCK")
	}
	scope := sessionQuery(sessFlag)
	if q != "" && sessFlag == "" && scope == q {
		scope = "" // a full block ID needs no scope
	}
	r, err := resolve(ctx, c, []string{"block"}, q, scope)
	if err != nil {
		return nil, err
	}
	if r.Status != "resolved" {
		return nil, r.failure("block")
	}
	return r.Target, nil
}

func statusText(st string) string {
	if st == "ambiguous" {
		return "is ambiguous"
	}
	return "not found"
}

// attach makes this connection a client of the session, as the reference CLI
// does before acting on it (PROTO-LIFE-001).
func attach(ctx context.Context, c *clientcore.Conn, sessionID string) error {
	return c.Call(ctx, "session.attach", map[string]string{"session_id": sessionID}, nil)
}

// shortID is the last 6 hex digits of an ID, as listings print it.
func shortID(id string) string {
	if len(id) < 6 {
		return id
	}
	return id[len(id)-6:]
}
