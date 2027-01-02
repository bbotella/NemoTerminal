// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type handler func(s *Server, c *conn, payload json.RawMessage) (any, *proto.Error)

// methods is the dispatch table. Every name here appears in help.all
// (SRV-API-001).
var methods map[string]handler

func init() {
	methods = map[string]handler{
		"session.prompt": blockPromptOnly("session.prompt"), "session.cancel_prompt": blockPromptOnly("session.cancel_prompt"),
		"server.pairing.admit":     (*Server).mGuest,
		"server.plugin_restart":    (*Server).mPluginRestart,
		"server.diagnostics":       (*Server).mDiagnostics,
		"server.status":            (*Server).mStatus,
		"server.version":           (*Server).mVersion,
		"server.whoami":            (*Server).mWhoami,
		"server.stop":              (*Server).mStop,
		"help.all":                 (*Server).mHelp,
		"session.help":             (*Server).mSessionHelp,
		"session.create":           (*Server).mSessionCreate,
		"session.list":             (*Server).mSessionList,
		"session.attach":           (*Server).mSessionAttach,
		"session.bootstrap":        (*Server).mSessionBootstrap,
		"hosts.list":               (*Server).mHostsList,
		"hosts.put":                (*Server).mHostsPut,
		"hosts.remove":             (*Server).mHostsRemove,
		"session.detach":           (*Server).mSessionDetach,
		"session.view":             (*Server).mSessionView,
		"session.list_clients":     (*Server).mSessionListClients,
		"session.open_items":       (*Server).mOpenItems,
		"session.new_window":       (*Server).mNewWindow,
		"session.new_split":        (*Server).mNewSplit,
		"session.new_block":        (*Server).mNewBlock, // detached.go
		"session.list_blocks":      (*Server).mListBlocks,
		"session.describe_block":   (*Server).mDescribeBlock,
		"session.focus_window":     (*Server).mFocusWindow,
		"session.focus_block":      (*Server).mFocusBlock,
		"session.zoom_block":       (*Server).mZoomBlock,
		"session.set_label":        (*Server).mSetSessionLabel,
		"session.set_window_label": (*Server).mSetWindowLabel,
		"session.set_block_label":  (*Server).mSetBlockLabel,
		"session.close_window":     (*Server).mCloseWindow,
		"session.destroy":          (*Server).mDestroy,
		"block.close":              (*Server).mBlockClose,
		"data.connect":             (*Server).mDataConnect,
		"block.method":             (*Server).mBlockMethod,
		"block.event":              (*Server).mBlockEvent, // block_event.go
		"session.own_block":        (*Server).mOwnBlock,   // ownership.go
		"session.disown_block":     (*Server).mDisownBlock,
		"client.key":               (*Server).mClientKey,
		"target.resolve":           (*Server).mResolve,
		"target.complete":          (*Server).mComplete,
		"client.undo_close":        (*Server).mUndoClose, // undo.go
	}
	registerNetworkMethods()
	maps.Copy(methods, layoutMethods) // layout_ops.go
}

func (s *Server) dispatch(c *conn, method string, payload json.RawMessage) (any, *proto.Error) {
	return s.dispatchFrom(c, method, payload, false)
}

// Only callbacks from the local configuration can address another
// session without subscribing the invoking connection (LUA-SCOPE-001).
// Keep the real caller for ownership checks, routing and attribution.
func (s *Server) dispatchFrom(c *conn, method string, payload json.RawMessage, configCall bool) (any, *proto.Error) {
	if localMethods[method] && c != nil && !localClient(c) {
		return nil, proto.Errorf("refused", "%s is restricted to local clients", method)
	}
	// TREE-ID-002: the router reads session_id before it looks the method
	// up; the method reads it strictly once it is known.
	payload, f := canonicalSession(method, payload, readFields(payload))
	if !configCall && !ownSessionArg[method] {
		if perr := s.routeSession(c, f); perr != nil {
			return nil, perr
		}
	}
	h, ok := methods[method]
	if !ok {
		h, ok = nemoMethods[method]
	}
	if !ok {
		if out, perr, ok := s.creatorMethod(c, method, payload); ok {
			return out, perr
		}
		if knownMethods[method] {
			// A method nemo lacks still reads its session_id first.
			if perr := checkSessionArg(method, f); perr != nil {
				return nil, perr
			}
			if perr := checkRequired(method, f); perr != nil {
				return nil, perr
			}
			return nil, proto.Errorf("not_supported", "nemo does not implement %q yet", method)
		}
		return nil, proto.Errorf("method_not_found", "netapi: no handler for method %q", method)
	}
	if perr := checkSessionArg(method, f); perr != nil {
		return nil, perr
	}
	if perr := checkRequired(method, f); perr != nil {
		return nil, perr
	}
	return s.idempotent(c, method, payload, func() (any, *proto.Error) { return h(s, c, payload) })
}

// decodeInput is decode for the methods that name their input in their
// errors (`client key request: decoding client.key input: ...`).
func decodeInput(payload json.RawMessage, v any, prefix string) *proto.Error {
	if len(payload) == 0 {
		return nil
	}
	if err := json.Unmarshal(payload, v); err != nil {
		return proto.Errorf("bad_request", "%s%v", prefix, err)
	}
	return nil
}

// absentSession reads an absent or zero session_id as "" (TREE-ID-002).
func absentSession(id string) string {
	if id == zeroSessionID {
		return ""
	}
	return id
}

func decode(payload json.RawMessage, v any) *proto.Error {
	if len(payload) == 0 {
		return nil
	}
	// Unknown fields are ignored (PROTO-REQ-004).
	if err := json.Unmarshal(payload, v); err != nil {
		return proto.Errorf("bad_request", "invalid request: %v", err)
	}
	return nil
}

// ---- events -------------------------------------------------------------

// emit sends a session event to every connection attached to the session.
// Called with s.mu held.
func (s *Server) emit(sess *Session, typ string, payload any) {
	s.processEvent(sess, typ, payload)
	switch typ {
	case "block_event", "client_connected", "client_disconnected", "client_connection_changed", "block_owner_changed":
		// Not part of the saved tree; resume records request their own
		// saves (resume.go).
	default:
		s.requestSave()
	}
	wrap := func(data any) obj {
		return o("type", "session_event", "payload", o("session_id", sess.ID, "event", o("type", typ, "payload", data)))
	}
	ev := wrap(payload)
	if typ == "block_created" || typ == "block_closed" {
		// Clients negotiating the older event schema receive only the ID.
		legacy := ev
		if fields, ok := payload.(obj); ok && len(fields) > 0 && fields[0].k == "block_id" {
			legacy = wrap(fields[:1])
		}
		send := func(c *conn) {
			if c.revision <= 31 {
				c.sendEvent(legacy)
			} else {
				c.sendEvent(ev)
			}
		}
		for c := range sess.clients {
			send(c)
		}
		for c := range s.conns {
			if c.watch != "" && !sess.clients[c] {
				send(c)
			}
		}
	} else {
		for c := range sess.clients {
			c.sendEvent(ev)
		}
		s.watchers(ev, typ == "block_event", sess.clients)
	}
	s.pluginEvent(ev)
}

func (s *Server) emitBlock(sess *Session, b *Block, name string, payload any) {
	s.emit(sess, "block_event", o("block_id", b.ID, "creator_name", b.Creator, "name", name, "payload", payload))
}

// unchanged replies to a successful tree request that kept the same
// revision. It still observes the current pane, as listing the session's
// blocks does (TREE-M-CLOSE-001). Called with s.mu held.
func (s *Server) unchanged(sess *Session) (any, *proto.Error) {
	s.noteActive(sess)
	return o("revision", sess.Revision), nil
}

// bump increases the revision and announces it (TREE-REV-001).
func (s *Server) bump(sess *Session) int64 {
	s.noteActive(sess)
	return s.bumpTree(sess)
}

// A transfer by itself records no visit in either session. Reading the
// resulting view or focusing a pane there does (LAYOUT-TRANSFER-001).
func (s *Server) bumpTree(sess *Session) int64 {
	for _, w := range sess.Windows {
		w.showFocused() // TREE-LAYER-004
		w.fixZoom()     // TREE-LAYER-006
		w.rememberLayer()
	}
	sess.Revision++
	s.emit(sess, "session_view_changed", o("revision", sess.Revision))
	return sess.Revision
}

// detach removes a closing connection from every session (TREE-M-ATTACH-001).
func (s *Server) detach(c *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detachLocked(c)
}

// detachLocked is detach with s.mu held.
func (s *Server) detachLocked(c *conn) {
	if !s.conns[c] {
		return
	}
	delete(s.conns, c)
	if s.mesh != nil {
		s.mesh.Detach(c.id)
	}
	c.cancelQuestions("")
	s.freeAllUndo(c, nil)            // TREE-UNDO-003
	s.failCalls(c)                   // CFG-PERFORM-003
	defer s.announceClient(c, false) // after its sessions report it gone, as observed
	s.dropClientStreams(c)
	for _, sess := range s.sessions {
		if sess.clients[c] {
			delete(sess.clients, c)
			s.releaseOwned(sess, c, "disconnect")
			s.emit(sess, "client_disconnected", o("client_id", c.id, "principal", c.principal))
		}
	}
}

// releaseOwned gives up the blocks c owns in sess, giving reason in each
// block_owner_changed; each passes to the next client waiting for it, if
// any (TREE-OWNER-006). c also leaves every line it waits in. Then the
// revision goes up once when a placed block changed hands (TREE-OWNER-002).
// Releasing a detached block changes no view (TREE-DETACHED-002). Called
// with s.mu held.
func (s *Server) releaseOwned(sess *Session, c *conn, reason string) {
	for _, g := range s.remotes {
		if g.key.local == sess.ID {
			delete(g.guests, c)
		}
	}
	released := false
	for _, b := range sess.allBlocks() {
		if reason != "lost" {
			// A lost client keeps its place in the line (TREE-OWNER-007).
			b.unqueue(c)
			b.forgetLost(c)
		}
		if b.owner == c {
			if reason == "lost" {
				b.lostFrom = c // given back if c returns (SRV-CLIENT-005)
			}
			released = s.giveUp(sess, b, c, reason) || released
		}
	}
	if reason != "lost" {
		dropDesired(sess, c) // TERM-RESIZE-005
	}
	if released {
		s.bump(sess)
	}
}

// loseClient keeps a client whose connection dropped without closing in
// the list as lost, when it was attached to a session, followed the server
// with session.attach_all, or installed scripts; it reports whether it did
// (SRV-CLIENT-004). Each session it was attached to gets
// client_connection_changed, and the blocks it owned are released with
// reason "lost". After Config.LostClientTTL it is removed as on a disconnect.
func (s *Server) loseClient(c *conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || !s.conns[c] {
		return false
	}
	keep := c.watch != "" || c.scripts
	for _, sess := range s.sessions {
		keep = keep || sess.clients[c]
	}
	if !keep {
		return false
	}
	if s.mesh != nil {
		s.mesh.Detach(c.id)
	}
	c.lostAt = time.Now()
	c.lostGen++
	s.failCalls(c) // CFG-PERFORM-003
	gen := c.lostGen
	s.dropClientStreams(c)
	for _, sess := range s.sessions {
		if sess.clients[c] {
			s.emit(sess, "client_connection_changed", append(o("client_id", c.id, "principal", c.principal), c.connectionState()...))
			s.releaseOwned(sess, c, "lost")
		}
	}
	time.AfterFunc(s.cfg.LostClientTTL, func() { s.expireClient(c, gen) })
	return true
}

// restoreClient brings a lost client back when a new connection takes it
// over (SRV-CLIENT-005): each session it is attached to gets
// client_connection_changed, then block_owner_changed with reason
// "restore" for each block it lost that nobody took since,
// then one session_view_changed when one of those is placed. Its expiry
// is cancelled. Called with s.mu held.
func (s *Server) restoreClient(c *conn) {
	c.lostAt = time.Time{}
	c.lostGen++
	for _, sess := range s.sessions {
		if !sess.clients[c] {
			continue
		}
		s.emit(sess, "client_connection_changed", append(o("client_id", c.id, "principal", c.principal), c.connectionState()...))
		placed := false
		for _, b := range sess.allBlocks() {
			if b.lostFrom == c && b.owner != c {
				// Whoever the block passed to meanwhile waits again,
				// next in line (TREE-OWNER-006).
				prev := b.owner
				if prev != nil {
					b.queue = append(b.queue, prev)
				}
				b.owner, b.lostFrom = c, nil
				placed = placed || b.win != nil
				s.ownerEvent(sess, b, prev, "restore")
			}
			if i := slices.Index(b.lostWait, c); i >= 0 {
				// Back in line, at its head (TREE-OWNER-007).
				b.lostWait = slices.Delete(b.lostWait, i, i+1)
				if b.owner != c && !slices.Contains(b.queue, c) {
					b.queue = append(b.queue, c)
				}
			}
		}
		if placed {
			s.bump(sess)
		}
	}
	for _, sess := range s.sessions {
		for _, b := range sess.allBlocks() {
			if b.lostFrom == c {
				b.lostFrom = nil
			}
		}
	}
}

// expireClient removes a client still lost since loss number gen:
// client_disconnected in each session it was attached to, then
// client_left (SRV-CLIENT-004).
func (s *Server) expireClient(c *conn, gen int) {
	s.mu.Lock()
	if s.stopping || !s.conns[c] || c.lostGen != gen || c.lostAt.IsZero() {
		s.mu.Unlock()
		return
	}
	s.detachLocked(c)
	s.mu.Unlock()
	s.maybeExitEmpty()
}

// ---- server.* -----------------------------------------------------------

func (s *Server) mStatus(c *conn, _ json.RawMessage) (any, *proto.Error) {
	s.mu.Lock()
	n := len(s.sessions)
	policy := s.devicePolicy
	preview := c != nil && c.revision > 31
	s.mu.Unlock()
	local := localClient(c)
	tail := proto.TailscaleStatus{State: "disabled"}
	pair := proto.PairingStatus{State: "off"}
	listeners := []any{o("endpoint", s.endpoint.String(), "addresses", []string{s.endpoint.Address}, "transport", localipc.Transport, "admission", "peer_credentials", "primary", true)}
	if s.mesh != nil {
		tail = s.mesh.TailStatus(local)
		pair = s.mesh.PairStatus(local)
		for _, l := range s.mesh.Listeners() {
			listeners = append(listeners, l)
		}
	}
	out := o("pid", os.Getpid(), "instance_id", s.instanceID, "host_id", s.hostID, "started_at", s.startedAt.Format(time.RFC3339Nano), "exit_empty", s.cfg.ExitEmpty, "session_count", n, "tailscale", tail, "api_revision", proto.APIRevision, "config", o("generation", 1, "hash", s.configHash), "listeners", listeners)
	if local {
		out = append(out, kv{"pairing", pair})
	}
	if preview {
		if policy.Managed {
			out = append(out, kv{"device_policy", policy})
		}
		if active := s.networkStatus(); local && len(active) > 0 {
			out = append(out, kv{"network_plugins", active})
		}
		if plugins := s.programIndex().status; len(plugins) > 0 {
			out = append(out, kv{"plugins", plugins})
		}
	}
	return out, nil
}

func (s *Server) mVersion(c *conn, _ json.RawMessage) (any, *proto.Error) {
	return o("rex_version", s.cfg.Version, "nemo_version", s.cfg.Version, "platform", runtime.GOOS+"_"+runtime.GOARCH, "commit", s.cfg.Commit, "built_at", s.cfg.BuiltAt, "dirty", buildDirty(), "api_revision", proto.APIRevision), nil
}

func (s *Server) mWhoami(c *conn, _ json.RawMessage) (any, *proto.Error) {
	return o("principal", c.principal, "account", s.account), nil
}

func (s *Server) mStop(c *conn, _ json.RawMessage) (any, *proto.Error) {
	go func() {
		time.Sleep(50 * time.Millisecond) // let the reply go out first
		s.Stop()
	}()
	return o(), nil
}

func (s *Server) mHelp(c *conn, _ json.RawMessage) (any, *proto.Error) {
	return json.RawMessage(helpJSON()), nil
}

// mSessionHelp is a session's view of the API (SRV-API-004). Its session
// was checked, and the caller's attachment, before the method ran.
func (s *Server) mSessionHelp(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req sessionReq
	if decode(payload, &req) == nil && req.SessionID != "" {
		s.mu.Lock()
		if sess, err := s.session(req.SessionID); err == nil {
			s.noteActive(sess)
		}
		s.mu.Unlock()
	}
	return json.RawMessage(sessionHelpJSON()), nil
}

// ---- sessions -----------------------------------------------------------

// layoutReq is a layout request node: a block or a split.
type layoutReq struct {
	Block *struct {
		Host    *string         `json:"host"`
		Flavor  string          `json:"flavor"`
		Options json.RawMessage `json:"options"`
		Label   string          `json:"label"`
	} `json:"block"`
	Split *struct {
		Direction string     `json:"direction"`
		Ratio     *float64   `json:"ratio"`
		Before    *layoutReq `json:"before"`
		After     *layoutReq `json:"after"`
	} `json:"split"`
}

// layoutProblem is what is wrong with a layout request, found before
// anything is built (TREE-M-LAYOUT-001): first an unknown split direction
// (decoding), then, in order, a node without exactly one of block or split,
// or a block without a flavor (validating). The validation message names
// the path to the node, `layout split before: ` or `layout split after: `
// for each level. decoding says which kind of problem it is.
func layoutProblem(r *layoutReq) (msg string, decoding bool) {
	var dir func(r *layoutReq) string
	dir = func(r *layoutReq) string {
		if r == nil || r.Split == nil {
			return ""
		}
		if d := r.Split.Direction; d != "horizontal" && d != "vertical" {
			return fmt.Sprintf("unknown split direction %q", d)
		}
		if m := dir(r.Split.Before); m != "" {
			return m
		}
		return dir(r.Split.After)
	}
	if m := dir(r); m != "" {
		return m, true
	}
	var check func(r *layoutReq) string
	check = func(r *layoutReq) string {
		switch {
		case r == nil:
			return ""
		case (r.Block == nil) == (r.Split == nil):
			return "layout must contain exactly one of block or split"
		case r.Block != nil:
			if r.Block.Flavor == "" {
				return "invalid block flavor: flavor is required"
			}
			return ""
		}
		if !ratioOK(r.Split.Ratio) {
			return "split ratio must be greater than 0 and less than 1"
		}
		if m := check(r.Split.Before); m != "" {
			return "layout split before: " + m
		}
		if m := check(r.Split.After); m != "" {
			return "layout split after: " + m
		}
		return ""
	}
	return check(r), false
}

// ratioOK says whether a split ratio is acceptable: absent or 0 (both mean
// the default, 0.5), or strictly between 0 and 1 (TREE-M-LAYOUT-001).
func ratioOK(r *float64) bool {
	return r == nil || *r == 0 || (*r > 0 && *r < 1)
}

// splitRatio is a valid split ratio with the default applied.
func splitRatio(r *float64) float64 {
	if r == nil || *r == 0 {
		return 0.5
	}
	return *r
}

// layoutInputErr is layoutProblem as new_window and new_split report it.
func layoutInputErr(r *layoutReq) *proto.Error {
	msg, decoding := layoutProblem(r)
	switch {
	case msg == "":
		return nil
	case decoding:
		return proto.Errorf("bad_request", "decoding input: %s", msg)
	}
	return proto.Errorf("bad_request", "input: validating: %s", msg)
}

// flavorErr is the error for a flavor that is not one of the reference's
// (TREE-M-LAYOUT-001).
func flavorErr(flavor string) *proto.Error {
	return proto.Errorf("not_found", "block flavor not found: %q", flavor)
}

// buildLayout creates the blocks of a layout request and starts their
// programs. Called with s.mu held. On error nothing is left running.
func (s *Server) buildLayout(c *conn, sess *Session, req *layoutReq) (*Node, []*Block, []string, *proto.Error) {
	n := req.count()
	if err := s.reserveBlocks(n); err != nil {
		return nil, nil, nil, err
	}
	defer func() { s.reservedBlocks -= n }()
	return s.buildReservedLayout(c, sess, req)
}

// A new session reserves its initial windows together. Other callers
// reserve a single tree via buildLayout.
func (s *Server) buildReservedLayout(c *conn, sess *Session, req *layoutReq) (*Node, []*Block, []string, *proto.Error) {
	var blocks []*Block
	var splits []string
	var build func(r *layoutReq) (*Node, *proto.Error)
	build = func(r *layoutReq) (*Node, *proto.Error) {
		switch {
		case r == nil:
			return nil, proto.Errorf("bad_request", "layout node is empty")
		case r.Block != nil:
			b, perr := s.newPlacedBlock(c, sess, r.Block.Host, r.Block.Flavor, r.Block.Label, r.Block.Options, false)
			if perr != nil {
				return nil, perr
			}
			blocks = append(blocks, b)
			return &Node{Block: b}, nil
		case r.Split != nil:
			ratio := splitRatio(r.Split.Ratio) // checked by layoutProblem
			if r.Split.Direction != "horizontal" && r.Split.Direction != "vertical" {
				return nil, proto.Errorf("bad_request", "direction must be horizontal or vertical")
			}
			before, err := build(r.Split.Before)
			if err != nil {
				return nil, err
			}
			after, err := build(r.Split.After)
			if err != nil {
				return nil, err
			}
			id := proto.NewID("split")
			splits = append(splits, id)
			n := &Node{SplitID: id, Direction: r.Split.Direction, Ratio: ratio, Before: before, After: after}
			before.parent, after.parent = n, n
			return n, nil
		}
		return nil, proto.Errorf("bad_request", "layout node needs block or split")
	}
	root, err := build(req)
	if err != nil {
		for _, b := range blocks {
			b.end()
		}
		return nil, nil, nil, err
	}
	return root, blocks, splits, nil
}

// newLayoutBlock starts a block that a layout places in a window.
func (s *Server) newLayoutBlock(c *conn, sess *Session, flavor string, opts json.RawMessage, label string) (*Block, *proto.Error) {
	return s.newBlockOf(c, sess, flavor, label, opts, false)
}

// announceBlocks emits the creation events of new blocks (TREE-M-NEWWIN-001).
func (s *Server) announceBlocks(sess *Session, c *conn, blocks []*Block) {
	for _, b := range blocks {
		s.emit(sess, "block_created", b.eventFields(""))
		if c != nil && sess.clients[c] {
			b.owner, b.lostFrom, b.lastOwner = c, nil, c.id
			s.syncOwnerKeys(b)
			s.emit(sess, "block_owner_changed", o("block_id", b.ID, "owner", c.id, "reason", "create"))
		}
		if b.remote != nil {
			go b.remote.syncOwner()
		}
		b.startLua()
		if b.hasTerminalUI() {
			s.emitBlock(sess, b, "process_changed", o("generation", 1, "foreground", nil))
		}
	}
}

func blockIDs(bs []*Block) []string {
	ids := make([]string, len(bs))
	for i, b := range bs {
		ids[i] = b.ID
	}
	return ids
}

func (s *Server) mSessionCreate(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Label          string `json:"label"`
		InitialWindows []struct {
			WindowLabel string     `json:"window_label"`
			Layout      *layoutReq `json:"layout"`
		} `json:"initial_windows"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// TREE-CAP-001, TREE-CAP-002, TREE-CAP-003: refused before anything
	// starts.
	// TREE-M-LAYOUT-001: an unknown direction anywhere is a decoding error
	// of the whole request; then each window's layout is validated. That
	// these come before the session, window and pane caps below is nemo's
	// choice: no probe has shown the reference's order.
	for _, iw := range req.InitialWindows {
		if msg, decoding := layoutProblem(iw.Layout); decoding {
			return nil, proto.Errorf("bad_request", "netapi: decoding args for %q: %s", "session.create", msg)
		}
	}
	for i, iw := range req.InitialWindows {
		if msg, _ := layoutProblem(iw.Layout); msg != "" {
			return nil, proto.Errorf("bad_request", "initial_windows[%d]: %s", i, msg)
		}
	}
	maxS, maxW, maxP := s.sessionLimit(), s.windowLimit(), s.paneLimit()
	if len(s.sessions) >= maxS {
		return nil, errSessionCap(maxS)
	}
	requiredBlocks := 0
	for i, iw := range req.InitialWindows {
		requiredBlocks += iw.Layout.count()
		if i >= maxW {
			return nil, prefixed(fmt.Sprintf("initial_windows[%d]", i), errWindowCap(maxW, "opening another"))
		}
		if n := iw.Layout.count(); n > maxP {
			return nil, prefixed(fmt.Sprintf("initial_windows[%d]", i), errPaneCap(proto.NewID("window"), n, maxP))
		}
	}
	if err := s.reserveBlocks(requiredBlocks); err != nil {
		return nil, err
	}
	defer func() { s.reservedBlocks -= requiredBlocks }()
	if req.Label == "" {
		req.Label = s.generateLabel()
	}
	sess := &Session{layout: &s.layout, ID: proto.NewID("session"), Label: req.Label, clients: map[*conn]bool{}, created: time.Now()}
	type winOut struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
		Revision int64    `json:"revision"`
	}
	var outs []winOut
	for _, iw := range req.InitialWindows {
		root, blocks, _, err := s.buildReservedLayout(c, sess, iw.Layout)
		if err != nil { // a window that cannot be built is named (TREE-M-LAYOUT-001)
			err = prefixed(fmt.Sprintf("initial_windows[%d]", len(outs)), err)
		}
		if err != nil {
			for _, w := range sess.Windows {
				for _, b := range w.blocks() {
					b.end()
				}
			}
			return nil, err
		}
		w := newWindow(sess, iw.WindowLabel, root)
		for _, b := range blocks {
			b.win = w
		}
		w.Focused = blocks[0].ID
		w.rememberLayer() // creation selects a pane but does not visit it (TREE-LAYER-004)
		sess.Windows = append(sess.Windows, w)
		if sess.Active == "" {
			sess.Active = w.ID
		}
		sess.Revision++
		outs = append(outs, winOut{WindowID: w.ID, BlockIDs: blockIDs(blocks), Revision: sess.Revision})
	}
	s.sessions = append(s.sessions, sess)
	for _, b := range sess.allBlocks() {
		b.startLua()
	}
	s.watchers(o("type", "session_created", "payload", o("session", o("session_id", sess.ID, "label", sess.Label))), false, nil)
	if len(outs) == 0 {
		// A session without windows is allowed; the reply then has no
		// initial_windows (TREE-EMPTY-001).
		return o("session_id", sess.ID), nil
	}
	return o("session_id", sess.ID, "initial_windows", outs), nil
}

func (s *Server) mSessionList(c *conn, _ json.RawMessage) (any, *proto.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	type item struct {
		SessionID string `json:"session_id"`
		Label     string `json:"label"`
	}
	out := []item{}
	for _, sess := range s.sessions {
		out = append(out, item{sess.ID, sess.Label})
	}
	return o("sessions", out), nil
}

type sessionReq struct {
	SessionID string `json:"session_id"`
}

// session finds a session by ID. Called with s.mu held.
func (s *Server) session(id string) (*Session, *proto.Error) {
	for _, sess := range s.sessions {
		if sess.ID == id {
			return sess, nil
		}
	}
	if id == "" {
		id = zeroSessionID // an absent ID reads as the zero one (TREE-ID-002)
	}
	return nil, proto.Errorf("session_not_found", "session %s not found", id)
}

func (s *Server) mSessionAttach(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req sessionReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	s.attachLocked(sess, c)
	return o("client_id", c.id, "view", s.viewJSON(sess, c)), nil
}

func (s *Server) mSessionView(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req sessionReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	// Reading a session's view records its focus in the caller's history
	// (LAYOUT-HISTORY-001, observed).
	s.noteFocus(c, sess)
	return s.viewJSON(sess, c), nil
}

func (s *Server) mSessionListClients(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req sessionReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	s.noteActive(sess)
	clients := []any{}
	for _, cl := range orderedClients(sess) {
		clients = append(clients, append(o("client_id", cl.id, "principal", cl.principal, "info", cl.info, "connected_at", cl.connected.Format(clientTime)), cl.connectionState()...))
	}
	return o("clients", clients), nil
}

func orderedClients(sess *Session) []*conn {
	var out []*conn
	for c := range sess.clients {
		out = append(out, c)
	}
	// Connection order (client IDs are time-ordered UUIDv7).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].id < out[j-1].id; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// buildDirty reports whether the binary was built from a modified tree.
func buildDirty() bool {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, st := range bi.Settings {
			if st.Key == "vcs.modified" {
				return st.Value == "true"
			}
		}
	}
	return false
}
