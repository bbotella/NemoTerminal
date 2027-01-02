// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
)

// Session restore (feature 009). The tree, IDs, labels, layout and each
// block's directory are saved; programs are not, and a restored block starts
// the user's shell in the saved directory (PERSIST-RESTORE-001).

const (
	saveDelay      = 300 * time.Millisecond
	generationStep = 1_000_000_000 // revision base per restore (PERSIST-RESTORE-002)
)

// restoreSessions rebuilds the saved sessions. Called by Serve before it
// accepts connections.
func (s *Server) restoreSessions() {
	if s.snapDir == "" {
		return
	}
	snap, err := persist.Load(s.snapDir)
	if err != nil {
		// A newer format is refused and never overwritten (PERSIST-FORMAT-002).
		s.log.Error("saved sessions not restored", "err", err)
		if errors.Is(err, persist.ErrNewerFormat) {
			s.snapDir = ""
			return
		}
		if moved, qerr := persist.Quarantine(s.snapDir); qerr == nil {
			s.log.Error("unreadable saved sessions moved aside", "path", moved)
		} else {
			// Never overwrite what could not be read.
			s.log.Error("saved sessions left in place; not saving", "err", qerr)
			s.snapDir = ""
			return
		}
		snap = nil
	}
	s.mu.Lock()
	s.generation = 1
	if snap != nil {
		s.generation = snap.Generation + 1
		// IDs are unique; a damaged file must not create two objects with
		// one ID (PERSIST-RESTORE-003).
		seen := map[string]bool{}
		dup := func(kind, id string) bool {
			if id == "" || seen[id] {
				s.log.Error("saved sessions: skipping a duplicate or empty ID", "kind", kind, "id", id)
				return true
			}
			seen[id] = true
			return false
		}
		s.restoreDup = dup
		defer func() { s.restoreDup = nil }()
		for _, ps := range snap.Sessions {
			if sess := s.restoreSession(ps); sess != nil {
				s.sessions = append(s.sessions, sess)
				for _, b := range sess.allBlocks() {
					b.startLua()
				}
			}
		}
	}
	n := len(s.sessions)
	pending := s.pendingResumes
	s.pendingResumes = nil
	s.mu.Unlock()
	if len(pending) > 0 {
		// The in-flight marks are on disk before any attempt
		// (OSC7577-RESTORE-007).
		s.saveSnapshot()
		s.startResumes(pending)
	}
	if snap != nil {
		s.log.Info("restored saved sessions", "sessions", n, "generation", s.generation)
	}
	s.requestSave()
	go s.saveLoop()
}

// restoreSession rebuilds one session. Called with s.mu held.
func (s *Server) restoreSession(ps persist.Session) *Session {
	if s.restoreDup("session", ps.ID) {
		return nil
	}
	sess := &Session{layout: &s.layout, ID: ps.ID, Label: ps.Label, Active: ps.Active, clients: map[*conn]bool{},
		created: ps.Created, Revision: s.generation * generationStep}
	for _, pw := range ps.Windows {
		if s.restoreDup("window", pw.ID) {
			continue
		}
		w := &Window{ID: pw.ID, Label: pw.Label, LayerID: pw.LayerID, Focused: pw.Focused, Zoomed: pw.Zoomed,
			FloatZoomed: pw.FloatZoomed, sess: sess}
		w.Root = s.restoreNode(pw.Root, nil, w, sess)
		if pw.TiledFocused != "" && w.Root.find(pw.TiledFocused) != nil {
			w.last = map[string]string{w.LayerID: pw.TiledFocused}
		}
		for _, pl := range pw.Floating {
			if s.restoreDup("layer", pl.ID) {
				continue
			}
			if root := s.restoreNode(pl.Root, nil, w, sess); root != nil {
				w.Floating = append(w.Floating, &Layer{ID: pl.ID, Bounds: rect(pl.Bounds), Minimized: pl.Minimized, Root: root})
				// The layer's last focused block outlives a restart
				// (TREE-LAYER-004, observed); a gone one is left out.
				if pl.Focused != "" && root.find(pl.Focused) != nil {
					if w.last == nil {
						w.last = map[string]string{}
					}
					w.last[pl.ID] = pl.Focused
				}
			}
		}
		if w.empty() {
			continue
		}
		for _, lid := range pw.RecentLayers {
			if lid == w.LayerID || w.layer(lid) != nil {
				w.layers = append(w.layers, lid)
			}
		}
		if w.find(w.Focused) == nil {
			w.Focused = ""
			w.refocus(nil)
		}
		// A zoomed block that did not come back has no zoom (FS-BLOCK-002);
		// a floating one saved before the two zooms were apart moves over.
		if w.Zoomed != "" && w.Root.find(w.Zoomed) == nil && w.FloatZoomed == "" {
			w.FloatZoomed, w.Zoomed = w.Zoomed, ""
		}
		w.fixZoom()
		sess.Windows = append(sess.Windows, w)
	}
	for _, pb := range ps.Detached {
		if pb == nil {
			continue
		}
		if b := s.restoreBlock(pb, nil, sess); b != nil {
			sess.Detached = append(sess.Detached, b)
		}
	}
	// A session without windows is restored too, as the reference does
	// (TREE-EMPTY-002).
	if findWindow(sess, sess.Active) == nil {
		sess.Active = ""
		if len(sess.Windows) > 0 {
			sess.Active = sess.Windows[0].ID
		}
	}
	return sess
}

// restoreBlock starts a saved block again in w (nil for a detached block).
// Called with s.mu held.
func (s *Server) restoreBlock(pb *persist.Block, w *Window, sess *Session) *Block {
	if s.restoreDup("block", pb.ID) {
		return nil
	}
	b := &Block{ID: pb.ID, Label: pb.Label, Creator: pb.Creator, Flavor: pb.Flavor, win: w, created: pb.Created}
	if b.created.IsZero() {
		b.created = time.Now()
	}
	if dest := pb.Remote; dest != nil {
		if dest.Host == "" || dest.HostID == "" || dest.SessionID == "" || dest.BlockID == "" {
			return nil
		}
		g := s.remoteFor(sess, dest.Host)
		if g.id != "" && (g.id != dest.SessionID || g.hostID != dest.HostID) || g.blocks[dest.BlockID] != nil {
			return nil
		}
		g.id, g.hostID = dest.SessionID, dest.HostID
		b.remote = &remoteBlock{group: g, id: dest.BlockID, ui: flavorUI(b.Creator, b.Flavor), retired: make(chan struct{})}
		g.blocks[dest.BlockID] = b
		return b
	}
	switch b.Creator {
	case AudioCreator:
		newAudioBlock(b)
		return b
	case OnboardingCreator: // ONBOARD-BLOCK-003
		b.ob = &onboardingBlock{step: pb.Step, gen: pb.Generation}
		return b
	case FSCreator, ViewerCreator:
		if s.cfg.NoFS || b.Flavor == FSFlavor {
			return nil
		}
		if err := s.filePanel(b, pb.Options); err != nil {
			if b.Flavor != BrowserFlavor || s.filePanel(b, nil) != nil {
				return nil
			}
		}
		return b
	}
	if b.Creator == TunnelCreator {
		// Listening again, on a new port if it had asked for port 0
		// (FWD-BLOCK-004).
		t, perr := s.newTunnel(b.Flavor, pb.Options, sess.ID)
		if perr != nil {
			s.log.Error("restoring a tunnel", "block", b.ID, "err", perr.Message)
			return nil
		}
		b.tun = t
		t.start(b)
		s.newPanel(b, &tunnelPanel{tun: t})
		return b
	}
	if b.Creator != "" && b.Creator != TerminalCreator {
		if d := s.programIndex().flavors[b.Flavor]; d != nil && d.name == b.Creator {
			s.external(b, sess.ID, d, pb.Options)
			return b
		}
		d := s.findType(b.Flavor)
		if d == nil {
			s.log.Warn("saved plugin is unavailable", "flavor", b.Flavor)
			return nil
		}
		var saved savedPlugin
		if len(pb.Options) != 0 && json.Unmarshal(pb.Options, &saved) != nil {
			return nil
		}
		s.newLuaPanel(b, sess.ID, d, saved.Options, saved.State)
		return b
	}
	opts := TerminalOptions{theme: pb.Theme}
	if filepath.IsAbs(pb.Shell) && isExecutable(pb.Shell) {
		opts.Shell = pb.Shell
	}
	if opts.Shell == "" && os.Getenv("SHELL") != "" && !isExecutable(os.Getenv("SHELL")) {
		opts.Shell = "/bin/sh"
	}
	if fi, err := os.Stat(pb.Cwd); err == nil && fi.IsDir() {
		opts.Cwd = pb.Cwd
	}
	if err := s.startTerminal(b, sess, opts); err != nil {
		s.log.Error("restoring a block", "block", b.ID, "err", err)
		return nil
	}
	if pb.Cols > 0 && pb.Rows > 0 {
		b.term.resize(pb.Cols, pb.Rows)
	}
	if p := s.chooseResume(b.term, pb.Resume, b.term.cmd.Path); p != nil {
		s.pendingResumes = append(s.pendingResumes, p)
	}
	return b
}

func (s *Server) restoreNode(pn *persist.Node, parent *Node, w *Window, sess *Session) *Node {
	if pn == nil {
		return nil
	}
	n := &Node{parent: parent}
	if pb := pn.Block; pb != nil {
		if n.Block = s.restoreBlock(pb, w, sess); n.Block == nil {
			return nil
		}
		return n
	}
	n.SplitID, n.Direction, n.Ratio = pn.SplitID, pn.Direction, pn.Ratio
	n.Before = s.restoreNode(pn.Before, n, w, sess)
	n.After = s.restoreNode(pn.After, n, w, sess)
	switch {
	case n.Before == nil && n.After == nil:
		return nil
	case n.Before == nil:
		n.After.parent = parent
		return n.After
	case n.After == nil:
		n.Before.parent = parent
		return n.Before
	}
	return n
}

// requestSave asks the save loop for a snapshot soon. Safe with s.mu held.
func (s *Server) requestSave() {
	if s.saveCh == nil {
		return
	}
	select {
	case s.saveCh <- struct{}{}:
	default:
	}
}

// saveLoop writes a snapshot shortly after changes (PERSIST-SAVE-001).
func (s *Server) saveLoop() {
	for {
		select {
		case <-s.stopped:
			return
		case <-s.saveCh:
		}
		select {
		case <-s.stopped:
			return
		case <-time.After(saveDelay):
		}
		s.saveSnapshot()
	}
}

type snapshotPane struct {
	pb *persist.Block
	t  *termBlock
}

// saveSnapshot writes the current state unless the server is stopping (the
// final snapshot is written by Stop before programs end).
func (s *Server) saveSnapshot() {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	if s.snapDir == "" || s.stopping && !s.finalSave {
		s.mu.Unlock()
		return
	}
	snap := &persist.Snapshot{Generation: s.generation, SavedAt: time.Now()}
	var cwds []snapshotPane
	var programs []*externalBlock
	block := func(b *Block) *persist.Block {
		pb := &persist.Block{ID: b.ID, Label: b.Label, Creator: b.Creator, Flavor: b.Flavor, Created: b.created}
		if x := b.external; x != nil {
			pb.Options = x.options
			programs = append(programs, x)
			return pb
		}
		if r := b.remote; r != nil {
			g := r.group
			pb.Remote = &persist.Remote{Host: g.key.host, HostID: g.hostID, SessionID: g.id, BlockID: r.id}
			return pb
		}
		if b.tun != nil {
			pb.Options = b.tun.options
		}
		if b.ob != nil {
			pb.Step, pb.Generation = b.ob.step, b.ob.gen
		}
		if b.term != nil && b.term.ui != nil {
			if saved := b.term.ui.saved.Load(); saved != nil {
				pb.Options = *saved
			}
		} else if b.term != nil {
			pb.Shell = b.term.shellPath
			pb.Theme = b.term.theme.Load()
			pb.Cols, pb.Rows = b.term.vt.Size()
			cwds = append(cwds, snapshotPane{pb, b.term})
		}
		return pb
	}
	var node func(n *Node) *persist.Node
	node = func(n *Node) *persist.Node {
		if n == nil {
			return nil
		}
		if b := n.Block; b != nil {
			if b.Flavor == FSFlavor {
				return nil // its split gives way to the other side (FS-BLOCK-002)
			}
			return &persist.Node{Block: block(b)}
		}
		before, after := node(n.Before), node(n.After)
		switch {
		case before == nil:
			return after
		case after == nil:
			return before
		}
		return &persist.Node{SplitID: n.SplitID, Direction: n.Direction, Ratio: n.Ratio, Before: before, After: after}
	}
	for _, sess := range s.sessions {
		ps := persist.Session{ID: sess.ID, Label: sess.Label, Active: sess.Active, Created: sess.created}
		for _, w := range sess.Windows {
			pw := persist.Window{ID: w.ID, Label: w.Label, LayerID: w.LayerID,
				Focused: w.Focused, Zoomed: w.Zoomed, FloatZoomed: w.FloatZoomed, Root: node(w.Root),
				TiledFocused: w.last[w.LayerID], RecentLayers: slices.Clone(w.layers)}
			for _, l := range w.Floating {
				pw.Floating = append(pw.Floating, persist.Layer{ID: l.ID, Bounds: l.Bounds, Minimized: l.Minimized, Root: node(l.Root),
					Focused: w.last[l.ID]})
			}
			ps.Windows = append(ps.Windows, pw)
		}
		for _, b := range sess.Detached {
			if b.ephemeral {
				continue // e.g. a rex.exec.session run: never restored (PERSIST-RESTORE-005)
			}
			ps.Detached = append(ps.Detached, block(b))
		}
		snap.Sessions = append(snap.Sessions, ps)
	}
	dir := s.snapDir
	s.mu.Unlock()
	snapshotPrograms(programs)
	// Directories are read without the lock: it can take a process lookup.
	dirs := snapshotCwds(cwds)
	for _, p := range cwds {
		p.pb.Cwd = p.t.cwd(dirs)
		p.pb.Resume = p.t.persistResume()
	}
	if err := persist.Save(dir, snap); err != nil {
		s.log.Error("saving sessions", "err", err)
	}
}

// cwd is the directory a restored block starts in: the foreground
// process's, else the program's, else where it started.
func (t *termBlock) cwd(dirs map[int]string) string {
	if fg := t.foreground(); fg > 0 {
		if dir := dirs[fg]; dir != "" {
			return dir
		}
		if p := procInfo(fg, ""); p.Cwd != "" {
			return p.Cwd
		}
	}
	t.mu.Lock()
	exited := t.exited
	t.mu.Unlock()
	if !exited && t.cmd != nil && t.cmd.Process != nil {
		if p := procInfo(t.cmd.Process.Pid, ""); p.Cwd != "" {
			return p.Cwd
		}
	}
	if t.cmd != nil {
		return t.cmd.Dir
	}
	return ""
}
