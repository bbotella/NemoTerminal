// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// printInspect writes `session inspect` output (TREE-CLI-INSPECT-001): the
// session view with the attached clients, as text or as one JSON object.
func printInspect(w io.Writer, view, clients json.RawMessage, asJSON bool, now time.Time) error {
	var cl struct {
		Clients json.RawMessage `json:"clients"`
	}
	_ = json.Unmarshal(clients, &cl)
	if asJSON {
		// The view object with the client list appended as "clients".
		v := bytes.TrimSpace(view)
		if len(v) < 2 || v[len(v)-1] != '}' {
			return printRaw(w, view)
		}
		list := cl.Clients
		if len(list) == 0 {
			list = json.RawMessage("[]")
		}
		var b bytes.Buffer
		b.Write(v[:len(v)-1])
		if len(bytes.TrimSpace(v[1:len(v)-1])) > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`"clients":`)
		b.Write(list)
		b.WriteByte('}')
		return printRaw(w, b.Bytes())
	}
	var v struct {
		SessionID    string `json:"session_id"`
		Label        string `json:"label"`
		ActiveWindow string `json:"active_window_id"`
		Windows      []struct {
			ID      string `json:"window_id"`
			Label   string `json:"label"`
			Focused string `json:"focused_block_id"`
			Layers  []struct {
				Blocks []json.RawMessage `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(view, &v); err != nil {
		return err
	}
	var list []struct {
		ID        string `json:"client_id"`
		Principal struct {
			Display   string `json:"display"`
			Transport string `json:"transport"`
		} `json:"principal"`
		ConnectedAt time.Time `json:"connected_at"`
	}
	_ = json.Unmarshal(cl.Clients, &list)
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	var b strings.Builder
	fmt.Fprintf(&b, "session: %s\nlabel: %s\nactive-window: %s\nwindows: %d\n", safe(v.SessionID), safe(v.Label), safe(dash(v.ActiveWindow)), len(v.Windows))
	if len(list) == 0 {
		b.WriteString("clients: -\n")
	} else {
		b.WriteString("clients:\n")
		for _, c := range list {
			fmt.Fprintf(&b, "  %s over %s  %s ago  %s\n", safe(c.Principal.Display), safe(c.Principal.Transport), age(now.Sub(c.ConnectedAt)), safe(c.ID))
		}
	}
	if len(v.Windows) == 0 {
		// A session without windows has no table (TREE-EMPTY-001).
		_, err := io.WriteString(w, trimLines(b.String()))
		return err
	}
	b.WriteString("\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "WINDOW\tLABEL\tACTIVE\tFOCUSED BLOCK\tBLOCKS")
	for _, win := range v.Windows {
		n := 0
		for _, l := range win.Layers {
			n += len(l.Blocks)
		}
		fmt.Fprintf(tw, "%s\t%s\t%t\t%s\t%d\n", safe(win.ID), safe(win.Label), win.ID == v.ActiveWindow, safe(dash(win.Focused)), n)
	}
	tw.Flush()
	_, err := io.WriteString(w, trimLines(b.String()))
	return err
}

// age is a short, whole-unit duration: 0s, 42s, 5m, 3h, 2d.
func age(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return strconv.Itoa(int(d/time.Second)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

// trimLines drops trailing spaces from every line, as the reference's
// tables have none.
func trimLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}
