// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package state keeps what the terminal UI needs to come back where it
// was and that the server does not hold (TUI-STATE-002): per server, the
// last session shown and the reconnect token, and the UI's own view
// state. Sessions, windows, layouts, focus and pane contents come back
// from the server itself (TUI-STATE-001).
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

// Version is the file's format; a file of another version is ignored.
const Version = 1

// MaxClip is the longest copy buffer kept; a longer one is not saved.
const MaxClip = 1 << 20

// MaxRecent is the most palette entries kept.
const MaxRecent = 100

// File is one server's state.
type File struct {
	Version int    `json:"version"`
	Server  string `json:"server"`
	// Session is the session shown last; Token the reconnect token of
	// the last connection (SRV-CLIENT-005).
	Session string `json:"session,omitempty"`
	Token   string `json:"reconnect_token,omitempty"`
	// PID is the UI process that wrote the file while it runs, 0 once it
	// ended cleanly. The server lets a token take back a client that is
	// still connected, so the token is offered again only when that
	// process is gone: after a crash, not beside a UI still running.
	PID int `json:"pid,omitempty"`
	// Sidebar is whether the sidebar was shown; nil when never toggled.
	Sidebar *bool `json:"sidebar,omitempty"`
	// Recent are the actions run from the palette, latest first.
	Recent []string `json:"palette_recent,omitempty"`
	// Clip is what was copied last (ui.paste).
	Clip string `json:"clip,omitempty"`
	// Scroll is scroll mode, when the UI was in it.
	Scroll *Scroll `json:"scroll,omitempty"`
	// Plugins holds client plugins' saved state, by plugin (TUI-PLUG-004).
	Plugins map[string]json.RawMessage `json:"plugins,omitempty"`
}

// Scroll is where scroll mode was on a pane: the first history line
// shown, the cursor and the last search.
type Scroll struct {
	Pane  string `json:"pane"`
	Top   int    `json:"top"`
	Line  int    `json:"line"`
	Col   int    `json:"col"`
	Query string `json:"query,omitempty"`
	Back  bool   `json:"back,omitempty"`
}

// Path is the file for server under dir, the state directory. The name
// is a hash, so any address makes a plain file name.
func Path(dir, server string) string {
	h := sha256.Sum256([]byte(server))
	return filepath.Join(dir, "tui", hex.EncodeToString(h[:8])+".json")
}

// Load reads the state at path for server. A missing, unreadable or
// foreign file gives a fresh state: it is never an error.
func Load(path, server string) File {
	fresh := File{Version: Version, Server: server}
	b, err := os.ReadFile(path)
	if err != nil {
		return fresh
	}
	var f File
	if json.Unmarshal(b, &f) != nil || f.Version != Version || f.Server != server {
		return fresh
	}
	return f
}

// Save writes f to path atomically, readable only by the user, making
// its directory as needed.
func Save(path string, f File) error {
	f.Version = Version
	if len(f.Clip) > MaxClip {
		f.Clip = ""
	}
	if len(f.Recent) > MaxRecent {
		f.Recent = f.Recent[:MaxRecent]
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// A directory made before, or by hand, is made private too.
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // after a successful rename there is nothing left to remove
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
