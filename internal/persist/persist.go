// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package persist is the versioned on-disk snapshot of a server's sessions
// (feature 009). It knows nothing about the server: it reads and writes
// plain structures.
package persist

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Version is the snapshot format this build writes. A snapshot with a
// higher version is refused, never overwritten (PERSIST-FORMAT-002).
const Version = 1

// ErrNewerFormat means the snapshot was written by a newer nemo.
var ErrNewerFormat = errors.New("saved sessions use a newer format")

// Snapshot is everything restored at start (PERSIST-SAVE-001).
type Snapshot struct {
	Version    int       `json:"version"`
	Generation int64     `json:"generation"` // starts done with this state
	SavedAt    time.Time `json:"saved_at"`
	Sessions   []Session `json:"sessions"`
}

type Session struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	Active  string    `json:"active_window_id,omitempty"`
	Created time.Time `json:"created"`
	Windows []Window  `json:"windows"`
	// Detached are the session's blocks outside any window; absent in
	// files written before nemo had them.
	Detached []*Block `json:"detached,omitempty"`
}

type Window struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	LayerID string `json:"layer_id"`
	Focused string `json:"focused_block_id,omitempty"`
	Zoomed  string `json:"zoomed_block_id,omitempty"`
	// FloatZoomed is a zoomed floating block; Zoomed is then the tiled
	// layer's zoom (older files kept either one in Zoomed).
	FloatZoomed string `json:"float_zoomed_block_id,omitempty"`
	// TiledFocused is the tiled layer's block that had focus last.
	TiledFocused string `json:"tiled_focused_block_id,omitempty"`
	// RecentLayers are the layers that had focus, newest first.
	RecentLayers []string `json:"recent_layer_ids,omitempty"`
	Root         *Node    `json:"root"`
	// Floating are the window's floating layers, back to front.
	Floating []Layer `json:"floating,omitempty"`
}

// Layer is a floating layer of a window.
type Layer struct {
	ID        string     `json:"id"`
	Bounds    [4]float64 `json:"bounds"`
	Minimized bool       `json:"minimized,omitempty"`
	Root      *Node      `json:"root"`
	// Focused is the layer's block that had focus last, which showing
	// the layer focuses again.
	Focused string `json:"focused_block_id,omitempty"`
}

// Node is a leaf (Block set) or a split.
type Node struct {
	Block     *Block  `json:"block,omitempty"`
	SplitID   string  `json:"split_id,omitempty"`
	Direction string  `json:"direction,omitempty"`
	Ratio     float64 `json:"ratio,omitempty"`
	Before    *Node   `json:"before,omitempty"`
	After     *Node   `json:"after,omitempty"`
}

// Remote identifies an existing remote block. Never persist its launch
// arguments, socket credentials or a command to play back.
type Remote struct {
	Host      string `json:"host"`
	HostID    string `json:"host_id"`
	SessionID string `json:"session_id"`
	BlockID   string `json:"block_id"`
}

// Theme contains only the user's validated default colors. Program
// overrides such as OSC 4 are transient.
type Theme struct {
	Background string   `json:"background,omitempty"`
	Foreground string   `json:"foreground,omitempty"`
	Cursor     string   `json:"cursor,omitempty"`
	Palette    []string `json:"palette,omitempty"`
	Scheme     string   `json:"scheme,omitempty"`
}

type Block struct {
	Theme   *Theme  `json:"theme,omitempty"`
	Shell   string  `json:"shell,omitempty"`
	Remote  *Remote `json:"remote,omitempty"`
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	Creator string  `json:"creator"`
	Flavor  string  `json:"flavor"`
	Cwd     string  `json:"cwd,omitempty"` // the process's directory when saved
	Cols    int     `json:"cols,omitempty"`
	Rows    int     `json:"rows,omitempty"`
	// Created keeps list order across restarts (TREE-M-BLOCKS-001); zero in
	// files written before it was saved.
	Created time.Time `json:"created,omitzero"`
	// Resume holds the block's program resume records (feature 010). They
	// may hold secrets, hence the file mode (OSC7577-SEC-004).
	Resume []ResumeRecord `json:"resume,omitempty"`
	// Options are a tunnel block's options, as they were given (FWD-BLOCK-004).
	Options json.RawMessage `json:"options,omitempty"`
	// Step and Generation are an onboarding block's state (ONBOARD-BLOCK-003).
	Step       string `json:"step,omitempty"`
	Generation int64  `json:"generation,omitempty"`
}

// ResumeRecord is a saved resume record with what the rules need to judge
// it again at restore. The pane's token is never saved.
type ResumeRecord struct {
	Pid         int      `json:"pid"`
	Time        int64    `json:"time"`
	Argv        []string `json:"argv,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	UID         int      `json:"uid"`
	InFlight    bool     `json:"in_flight,omitempty"`
	OwnerName   string   `json:"owner_name,omitempty"`
	Launch      []string `json:"launch,omitempty"`
	ProgramPath string   `json:"program_path,omitempty"`
	// RestartPath is the PATH entry found at launch, which can differ
	// from ProgramPath for a script or a symlink.
	RestartPath string `json:"restart_path,omitempty"`
	Wrapped     bool   `json:"wrapped,omitempty"`
	Depth       int    `json:"depth,omitempty"`
	Detected    bool   `json:"detected,omitempty"`
	// Command is the command trusted when saved; empty when untrusted.
	Command []string `json:"command,omitempty"`
}

// Dir is where one server keeps its snapshot below a state directory:
// servers/<sha256 of the endpoint>, so servers can share a state directory
// and a client can find it from the endpoint alone (PERSIST-PATH-001).
func Dir(stateDir, endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return filepath.Join(stateDir, "servers", hex.EncodeToString(sum[:]))
}

func file(dir string) string { return filepath.Join(dir, "snapshot.json") }

// Save writes the snapshot atomically with mode 0600 in a 0700 directory
// (PERSIST-SAVE-002).
func Save(dir string, s *Snapshot) error {
	s.Version = Version
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if _, err := Load(dir); errors.Is(err, ErrNewerFormat) {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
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
	return os.Rename(tmp.Name(), file(dir))
}

// Load reads the snapshot. A missing snapshot gives (nil, nil).
func Load(dir string) (*Snapshot, error) {
	b, err := os.ReadFile(file(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return nil, fmt.Errorf("reading saved sessions: %w", err)
	}
	if head.Version > Version {
		return nil, fmt.Errorf("%w (version %d; this nemo reads up to %d)", ErrNewerFormat, head.Version, Version)
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("reading saved sessions: %w", err)
	}
	return &s, nil
}

// Quarantine moves an unreadable snapshot aside, so that the next save does
// not destroy it, and returns its new path (PERSIST-FORMAT-003).
func Quarantine(dir string) (string, error) {
	dst := file(dir) + ".corrupt-" + time.Now().UTC().Format("20060102T150405Z")
	if err := os.Rename(file(dir), dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Discard deletes the saved sessions (PERSIST-DISCARD-001).
func Discard(dir string) error {
	err := os.Remove(file(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
