// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/internal/streamrelay"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
	"github.com/spf13/cobra"
)

const (
	tunnelCreator = "com.superlogical.tunnel"
	dataBytes     = "rex.data.bytes.v1"
)

func newForwardCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "forward",
		Short: "Carry TCP connections and Unix sockets between here and the server",
		Long: `Forward connections through the server, as ssh -L and -R do, with tunnel blocks
in a session that outlive a dropped connection.`,
	}
	cmd.AddCommand(newForwardNewCmd(g), newForwardOpenCmd(g), newForwardShareCmd(g), newForwardAgentCmd(g), newForwardLsCmd(g), newForwardCloseCmd(g))
	return cmd
}

func newForwardNewCmd(g *globals) *cobra.Command {
	var locals, remotes []string
	var session string
	cmd := &cobra.Command{
		Use:   "new (-L|-R) ([bind_address:]port|socket):(host:hostport|socket)...",
		Short: "Carry ports and sockets until stopped",
		Long: `Forward connections through the server.

-L [bind_address:]port:host:hostport accepts connections on this machine and
makes each one to host:hostport from the server's side. -R does the reverse:
the server accepts, and this machine connects onward. The bind address is
127.0.0.1 unless given; * means every interface, and port 0 takes any free
port. Either end may be a Unix socket instead: any part holding a slash is a
socket's path. A server path must be absolute or begin with ~/ (the server
account's home); a path here may be relative. Paths cannot hold colons.

  -L 8080:localhost:3000            local port 8080 reaches port 3000 there
  -L /tmp/d.sock:/run/docker.sock   a local socket reaches the server's Docker
  -R 9000:localhost:9000            port 9000 there reaches port 9000 here

The forwards live as tunnel blocks in the session given with --session, or the
default one. The command stays in the foreground, quiet unless -v is given,
until it is interrupted, which closes its blocks, or until none of its
forwards is left. When its connection to the server drops it connects again
and carries on; connections that were open are reset. If the session goes
away it exits with status 3.

A killed run leaves its blocks behind: running the same command again from
this machine takes them over, unless the listening end asked for port 0. A
server socket is matched by its path as typed. Sockets that a forward listens
on get mode 0600 and any missing directories, replace a dead socket left at
the path, and are removed when the forward ends.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var specs []*fwdSpec
			for _, v := range locals {
				f, err := parseForward(v, false)
				if err != nil {
					return exitErr(exitUsage, err)
				}
				specs = append(specs, f)
			}
			for _, v := range remotes {
				f, err := parseForward(v, true)
				if err != nil {
					return exitErr(exitUsage, err)
				}
				specs = append(specs, f)
			}
			if len(specs) == 0 {
				return usageErr("give at least one -L or -R")
			}
			g.clientLabel = hostLabel()
			return runForwards(cmd.Context(), g, session, specs, nil)
		},
	}
	f := cmd.Flags()
	f.StringArrayVarP(&locals, "local", "L", nil, "accept here and connect from the server (repeatable)")
	f.StringArrayVarP(&remotes, "remote", "R", nil, "accept on the server and connect from here (repeatable)")
	f.StringVarP(&session, "session", "s", "", "make the tunnel blocks in session `SESSION`")
	return cmd
}

// ---- running forwards -------------------------------------------------------

// fwdLog writes the forwarder's log lines: warnings always, the rest with
// -v (FWD-CLI-NEW-001).
type fwdLog struct {
	w       io.Writer
	verbose bool
	mu      sync.Mutex
}

func (l *fwdLog) line(level, msg string, kv ...any) {
	if level != "WARN" && !l.verbose {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %-5s %s", time.Now().Format("2006/01/02 15:04:05"), level, msg)
	for i := 0; i+1 < len(kv); i += 2 {
		v := fmt.Sprint(kv[i+1])
		if v == "" || strings.ContainsAny(v, " \"=") {
			v = strconv.Quote(v)
		}
		fmt.Fprintf(&b, " %s=%s", kv[i], v)
	}
	l.mu.Lock()
	fmt.Fprintln(l.w, b.String())
	l.mu.Unlock()
}

func (l *fwdLog) debug(msg string, kv ...any) { l.line("DEBUG", msg, kv...) }
func (l *fwdLog) info(msg string, kv ...any)  { l.line("INFO", msg, kv...) }
func (l *fwdLog) warn(msg string, kv ...any)  { l.line("WARN", msg, kv...) }

// forward is one running -L or -R.
type forward struct {
	spec    *fwdSpec
	blockID string
	ln      net.Listener // -L: where this machine accepts
	stopped bool
}

// relayHandle ends one carried connection.
type relayHandle struct{ cancel context.CancelFunc }

// forwarder runs a set of forwards over one control connection, which it
// replaces when it drops.
type forwarder struct {
	g    *globals
	log  *fwdLog
	sid  string
	info proto.ClientInfo

	mu       sync.Mutex
	c        *clientcore.Conn
	clientID string
	forwards []*forward
	relays   map[*relayHandle]bool
	done     chan error    // the end of the run, and why
	ended    chan struct{} // closed at the end of the run
	endOnce  sync.Once

	// ready, when set, hears where each forward listens once it does: an
	// address here for -L, the server's tunnel address for -R.
	ready func(fw *forwarder, addr string)
}

func runForwards(ctx context.Context, g *globals, session string, specs []*fwdSpec, ready func(*forwarder, string)) error {
	c, err := g.dial(ctx, true)
	if err != nil {
		return err
	}
	fw := &forwarder{g: g, log: &fwdLog{w: os.Stderr, verbose: g.verbose > 0}, c: c, clientID: c.Welcome.Client.ID,
		info: g.clientInfo(), relays: map[*relayHandle]bool{}, done: make(chan error, 1), ended: make(chan struct{}), ready: ready}
	rctx, cancel := g.ctx(ctx)
	fw.sid, err = resolveSession(rctx, c, session)
	if err == nil {
		err = attach(rctx, c, fw.sid)
	}
	var tunnels []tunnelState
	if err == nil {
		tunnels, err = sessionTunnels(rctx, c, fw.sid)
	}
	cancel()
	if err != nil {
		c.Close()
		return err
	}
	adopted := map[string]bool{}
	for _, f := range specs {
		fwd := &forward{spec: f}
		if err := fw.setUp(ctx, fwd, tunnels, adopted); err != nil {
			fw.closeAll()
			c.Close()
			return err
		}
		fw.forwards = append(fw.forwards, fwd)
	}
	for _, t := range tunnels {
		if t.state == "orphaned" && !adopted[t.BlockID] {
			fw.log.warn("found a forward that nothing is carrying; nemo forward close can close it", "block", t.BlockID, "label", t.Label)
		}
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go fw.watch(ctx, c)
	select {
	case <-sigs:
		fw.closeAll()
		return nil
	case err := <-fw.done:
		return err
	}
}

// setUp listens (for -L), then takes over a block an earlier run left or
// makes a new one.
func (fw *forwarder) setUp(ctx context.Context, fwd *forward, tunnels []tunnelState, adopted map[string]bool) error {
	f := fwd.spec
	here := f.connectText() // -R: where this machine connects
	if !f.remote {
		ln, err := listenHere(f)
		if err != nil {
			return fmt.Errorf("listening for %s: streamrelay: %v", f, err)
		}
		fwd.ln = ln
		here = ln.Addr().String()
	}
	rctx, cancel := fw.g.ctx(ctx)
	defer cancel()
	if f.adoptable() {
		for _, t := range tunnels {
			// An agent forward takes over any agent tunnel, whatever
			// agent it carried (FWD-CLI-AGENT-002).
			same := t.Label == f.label()
			if f.agent {
				same = t.Info.SSHAgent
			}
			if !same || t.Flavor != f.flavor() || adopted[t.BlockID] || !t.mayAdopt(fw.info.Label) {
				continue
			}
			if err := fw.c.Call(rctx, "session.own_block", map[string]any{"session_id": fw.sid, "block_ids": []string{t.BlockID}, "mode": "take"}, nil); err != nil {
				continue
			}
			adopted[t.BlockID] = true
			fwd.blockID = t.BlockID
			fw.log.info("adopted a block that an earlier nemo forward left behind", "forward", f.String(), "block", t.BlockID)
			break
		}
	}
	if fwd.blockID == "" && f.agent {
		fw.replaceAgent(rctx, tunnels)
	}
	if fwd.blockID == "" {
		var made struct {
			BlockID string `json:"block_id"`
		}
		err := fw.c.Call(rctx, "session.new_block", map[string]any{"session_id": fw.sid, "flavor": f.flavor(), "options": f.blockOptions(here), "label": f.label()}, &made)
		if err != nil {
			if fwd.ln != nil {
				fwd.ln.Close()
			}
			return fmt.Errorf("creating the block for %s: %w", f, err)
		}
		fwd.blockID = made.BlockID
		fw.log.debug("created a tunnel block", "forward", f.String(), "block", made.BlockID)
	}
	if f.remote {
		var info struct {
			Address string `json:"address"`
		}
		err := fw.c.Call(rctx, "block.method", map[string]any{"session_id": fw.sid, "block_id": fwd.blockID, "method": "info"}, &info)
		if err != nil {
			if fw.ready != nil {
				return fmt.Errorf("asking where %s listens: %w", f, err)
			}
			return nil
		}
		fw.log.info("forwarding", "listen", info.Address, "on", fw.c.Origin().String(), "to", f.connectText())
		if fw.ready != nil {
			fw.ready(fw, info.Address)
		}
		return nil
	}
	fw.log.info("forwarding", "listen", here, "to", f.connectText(), "via", fw.c.Origin().String())
	if fw.ready != nil {
		fw.ready(fw, here)
	}
	go fw.acceptLoop(ctx, fwd)
	return nil
}

// hostLabel is the machine's short host name.
func hostLabel() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	h, _, _ = strings.Cut(h, ".")
	return h
}

// listenHere opens the listening end of a -L forward on this machine.
func listenHere(f *fwdSpec) (net.Listener, error) {
	if f.listenPath != "" {
		return streamrelay.ListenUnix(f.listenPath)
	}
	return net.Listen("tcp", net.JoinHostPort(f.bind, strconv.Itoa(int(f.port))))
}

// newConnRef names one stream: conn: and 16 random bytes in base 32.
func newConnRef() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return "conn:" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
}

func (fw *forwarder) conn() (*clientcore.Conn, string) {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	return fw.c, fw.clientID
}

// acceptLoop carries each connection a -L forward accepts.
func (fw *forwarder) acceptLoop(ctx context.Context, fwd *forward) {
	for {
		nc, err := fwd.ln.Accept()
		if err != nil {
			return
		}
		go fw.carry(ctx, fwd, nc, newConnRef())
	}
}

// carry opens a stream for ref and relays nc over it. For -R, nc is nil
// and this machine connects onward once the stream is open.
func (fw *forwarder) carry(ctx context.Context, fwd *forward, nc net.Conn, ref string) {
	c, _ := fw.conn()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h := &relayHandle{cancel}
	fw.mu.Lock()
	fw.relays[h] = true
	fw.mu.Unlock()
	defer func() {
		fw.mu.Lock()
		delete(fw.relays, h)
		fw.mu.Unlock()
	}()
	fail := func(err error) {
		fw.log.debug("connection closed", "forward", fwd.spec.String(), "err", err)
		if nc != nil {
			if tc, ok := nc.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
			nc.Close()
		}
	}
	var tk struct {
		Ticket string `json:"ticket"`
	}
	octx, ocancel := context.WithTimeout(ctx, 30*time.Second)
	defer ocancel()
	if err := c.Call(octx, "data.connect", map[string]any{"session_id": fw.sid, "block_id": fwd.blockID, "data_ref_id": ref, "subprotocol": dataBytes}, &tk); err != nil {
		fail(err)
		return
	}
	d, err := c.OpenBytes(octx, tk.Ticket)
	if err != nil {
		fail(err)
		return
	}
	ws := d.WS()
	if nc == nil {
		network := "tcp"
		if fwd.spec.connectPath != "" {
			network = "unix"
		}
		nc, err = net.DialTimeout(network, fwd.spec.connectText(), 10*time.Second)
		if err != nil {
			fw.log.debug("could not connect", "forward", fwd.spec.String(), "err", err)
			ws.Close(websocket.StatusGoingAway, "the target refused the connection")
			return
		}
	}
	peer := ""
	if a := nc.RemoteAddr(); a != nil && a.String() != "" && a.Network() == "tcp" {
		peer = a.String()
	}
	fw.log.debug("connection opened", "forward", fwd.spec.String(), "peer", peer)
	switch streamrelay.Relay(ctx, ws, nc) {
	case streamrelay.Done:
		ws.Close(websocket.StatusNormalClosure, "")
		fw.log.debug("connection closed", "forward", fwd.spec.String(), "peer", peer)
	case streamrelay.SocketFailed:
		ws.Close(websocket.StatusGoingAway, "the connection failed")
	default:
		ws.CloseNow()
	}
}

// watch follows the connection's events, and connects again when it
// drops.
func (fw *forwarder) watch(ctx context.Context, c *clientcore.Conn) {
	for {
		// The events channel closes, after the last event, when the
		// connection drops.
		for ev := range c.Events() {
			fw.event(ctx, ev.Payload)
		}
		select {
		case <-fw.ended:
			return
		default:
		}
		fw.resetRelays()
		nc, err := fw.reconnect(ctx)
		if err != nil {
			fw.finish(err)
			return
		}
		c = nc
	}
}

func (fw *forwarder) event(ctx context.Context, raw json.RawMessage) {
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			SessionID string `json:"session_id"`
			Event     struct {
				Type    string `json:"type"`
				Payload struct {
					BlockID string `json:"block_id"`
					Name    string `json:"name"`
					Payload struct {
						Ref    string `json:"ref"`
						Client string `json:"client"`
					} `json:"payload"`
				} `json:"payload"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Payload.SessionID != fw.sid {
		return
	}
	if ev.Type == "session_destroyed" {
		fw.finish(exitErr(exitTarget, fmt.Errorf("session …%s is gone, so its forwards stopped", shortID(fw.sid))))
		return
	}
	e := ev.Payload.Event
	switch e.Type {
	case "block_closed":
		fw.stop(e.Payload.BlockID, "the forward's block was closed on the server, so the forward stopped")
	case "block_event":
		_, me := fw.conn()
		if e.Payload.Name != "connection_requested" || e.Payload.Payload.Client != me {
			return
		}
		if fwd := fw.byBlock(e.Payload.BlockID); fwd != nil && fwd.spec.remote {
			go fw.carry(ctx, fwd, nil, e.Payload.Payload.Ref)
		}
	}
}

func (fw *forwarder) byBlock(id string) *forward {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	for _, f := range fw.forwards {
		if f.blockID == id && !f.stopped {
			return f
		}
	}
	return nil
}

// stop ends one forward whose block went away, and the run once none is
// left.
func (fw *forwarder) stop(blockID, why string) {
	fw.mu.Lock()
	var fwd *forward
	left := 0
	for _, f := range fw.forwards {
		if f.blockID == blockID && !f.stopped {
			f.stopped, fwd = true, f
		}
		if !f.stopped {
			left++
		}
	}
	fw.mu.Unlock()
	if fwd == nil {
		return
	}
	if fwd.ln != nil {
		fwd.ln.Close()
	}
	fw.log.warn(why, "forward", fwd.spec.String(), "block", blockID)
	if left == 0 {
		fw.finish(nil)
	}
}

func (fw *forwarder) finish(err error) {
	fw.mu.Lock()
	for _, f := range fw.forwards {
		if f.ln != nil {
			f.ln.Close()
		}
	}
	fw.mu.Unlock()
	fw.endOnce.Do(func() {
		close(fw.ended)
		fw.done <- err
	})
}

func (fw *forwarder) resetRelays() {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	for h := range fw.relays {
		h.cancel()
	}
}

// reconnect connects again, taking back the same client if the server
// still knows it, else taking back the blocks (FWD-CLI-NEW-003).
func (fw *forwarder) reconnect(ctx context.Context) (*clientcore.Conn, error) {
	old, oldID := fw.conn()
	token := old.Welcome.Client.ReconnectToken
	wait := 500 * time.Millisecond
	for {
		dctx, cancel := context.WithTimeout(ctx, fw.g.timeout)
		c, err := clientcore.DialResume(dctx, old.Origin(), fw.info, token)
		cancel()
		if err != nil {
			fw.log.debug("could not reconnect", "err", err, "retry", wait)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			wait = min(wait*2, 10*time.Second)
			continue
		}
		fw.mu.Lock()
		fw.c, fw.clientID = c, c.Welcome.Client.ID
		fw.mu.Unlock()
		if c.Welcome.Client.ID == oldID {
			fw.log.info("reconnected")
			return c, nil
		}
		fw.log.info("reconnected as a new client")
		rctx, cancel := fw.g.ctx(ctx)
		err = attach(rctx, c, fw.sid)
		var tunnels []tunnelState
		if err == nil {
			tunnels, err = sessionTunnels(rctx, c, fw.sid)
		}
		if err != nil {
			cancel()
			if perr := (*proto.Error)(nil); errors.As(err, &perr) && perr.Code == "not_found" {
				return nil, exitErr(exitTarget, fmt.Errorf("session …%s is gone, so its forwards stopped", shortID(fw.sid)))
			}
			var ee *exitError
			if errors.As(err, &ee) && ee.code == exitTarget {
				return nil, exitErr(exitTarget, fmt.Errorf("session …%s is gone, so its forwards stopped", shortID(fw.sid)))
			}
			c.Close()
			fw.log.debug("could not take the forwards back", "err", err, "retry", wait)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			wait = min(wait*2, 10*time.Second)
			continue
		}
		have := map[string]bool{}
		for _, t := range tunnels {
			have[t.BlockID] = true
		}
		fw.mu.Lock()
		fwds := append([]*forward(nil), fw.forwards...)
		fw.mu.Unlock()
		for _, f := range fwds {
			if f.stopped {
				continue
			}
			if !have[f.blockID] {
				fw.stop(f.blockID, "the forward's block was closed on the server, so the forward stopped")
				continue
			}
			if err := c.Call(rctx, "session.own_block", map[string]any{"session_id": fw.sid, "block_ids": []string{f.blockID}, "mode": "take"}, nil); err == nil {
				fw.log.debug("took back the block", "forward", f.spec.String(), "block", f.blockID)
			}
		}
		cancel()
		return c, nil
	}
}

// closeAll closes the forwards' blocks and listeners, at the end of a run.
func (fw *forwarder) closeAll() {
	c, _ := fw.conn()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Marked stopped first, so the block_closed events these closes bring
	// are not reported as closes from elsewhere.
	fw.mu.Lock()
	var closing []string
	for _, f := range fw.forwards {
		if f.ln != nil {
			f.ln.Close()
		}
		if f.blockID != "" && !f.stopped {
			f.stopped = true
			closing = append(closing, f.blockID)
		}
	}
	fw.mu.Unlock()
	for _, id := range closing {
		_ = c.Call(ctx, "block.close", map[string]any{"session_id": fw.sid, "block_id": id}, nil)
	}
	fw.resetRelays()
}

// ---- what a session's tunnels are doing -----------------------------------

// tunnelState is a tunnel block with what its info and the session's
// clients say (FWD-CLI-LS-001).
type tunnelState struct {
	SessionID string
	BlockID   string
	Label     string
	Flavor    string
	Owner     string
	Info      struct {
		Flavor        string `json:"flavor"`
		Target        string `json:"target"`
		Address       string `json:"address"`
		ClientAddress string `json:"client_address"`
		ClientTarget  string `json:"client_target"`
		SSHAgent      bool   `json:"ssh_agent"`
		LastOwner     string `json:"last_owner"`
		Connections   int    `json:"connections"`
	}
	state       string // active, away or orphaned
	client      string
	clientLabel string
	lastLabel   string // the label of the last owner's client, if the server still has it
	lastGone    bool   // the last owner is not one of the session's clients
}

// mayAdopt reports whether a new run labelled label may take the block
// over: nothing carries it and no client elsewhere may come back for it.
func (t *tunnelState) mayAdopt(label string) bool {
	switch t.state {
	case "orphaned":
		return true
	case "away":
		return t.lastLabel == label
	}
	return false
}

func sessionTunnels(ctx context.Context, c *clientcore.Conn, sid string) ([]tunnelState, error) {
	var blocks struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
			Label   string `json:"label"`
			Creator string `json:"creator_name"`
			Flavor  string `json:"flavor"`
			Owner   string `json:"owner"`
		} `json:"blocks"`
	}
	if err := c.Call(ctx, "session.list_blocks", map[string]any{"session_id": sid}, &blocks); err != nil {
		return nil, err
	}
	var clients struct {
		Clients []struct {
			ClientID string `json:"client_id"`
			Info     struct {
				Label string `json:"label"`
			} `json:"info"`
			State string `json:"connection_state"`
		} `json:"clients"`
	}
	if err := c.Call(ctx, "session.list_clients", map[string]any{"session_id": sid}, &clients); err != nil {
		return nil, err
	}
	var out []tunnelState
	for _, b := range blocks.Blocks {
		if b.Creator != tunnelCreator {
			continue
		}
		t := tunnelState{SessionID: sid, BlockID: b.BlockID, Label: b.Label, Flavor: b.Flavor, Owner: b.Owner}
		if err := c.Call(ctx, "block.method", map[string]any{"session_id": sid, "block_id": b.BlockID, "method": "info"}, &t.Info); err != nil {
			continue // closed meanwhile
		}
		t.state, t.lastGone = "orphaned", true
		for _, cl := range clients.Clients {
			switch {
			case b.Owner != "" && cl.ClientID == b.Owner && cl.State != "lost":
				t.state, t.client, t.clientLabel = "active", cl.ClientID, cl.Info.Label
			case cl.ClientID == t.Info.LastOwner:
				t.lastGone, t.lastLabel = false, cl.Info.Label
			}
		}
		if t.state != "active" && !t.lastGone {
			for _, cl := range clients.Clients {
				if cl.ClientID == t.Info.LastOwner && cl.State == "lost" {
					t.state, t.client, t.clientLabel = "away", cl.ClientID, cl.Info.Label
				}
			}
		}
		out = append(out, t)
	}
	return out, nil
}

func (t *tunnelState) direction() (string, string) {
	if t.Info.Flavor == "listen" {
		return "remote", "server -> client"
	}
	return "local", "client -> server"
}

func (t *tunnelState) ends() (listen, connect string) {
	if t.Info.Flavor == "listen" {
		return t.Info.Address, t.Info.ClientTarget
	}
	return t.Info.ClientAddress, t.Info.Target
}

// ---- forward ls and forward close ----------------------------------------------

func newForwardLsCmd(g *globals) *cobra.Command {
	var session string
	var all, asJSON, quiet, short bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List a session's forwards",
		Long: `Show the forwards of a session.

In STATE, active means the client running the forward is connected, away that
the client has dropped and may still return, and orphaned that no client
runs it any more, as when the nemo forward new running it was killed. A listen
tunnel left orphaned keeps its port or socket on the server but ends each
connection at once; this command warns about such forwards, which nemo
forward close can end.

DIRECTION reads client -> server for -L forwards and server -> client for -R
forwards. The LISTEN and CONNECT columns hold an address and port or a
socket's path, or - where the client gave none.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			c, err := g.dial(ctx, true)
			if err != nil {
				return err
			}
			defer c.Close()
			sc, err := scopeFor(ctx, c, g, session, "", all)
			if err != nil {
				return err
			}
			if _, err := views(ctx, c, sc); err != nil {
				return err
			}
			var ts []tunnelState
			orphans := map[string]int{}
			labels := map[string]string{}
			var order []string
			for _, s := range sc.sessions {
				got, err := sessionTunnels(ctx, c, s.SessionID)
				if err != nil {
					return err
				}
				for i := range got {
					if got[i].state == "orphaned" {
						if orphans[s.SessionID] == 0 {
							order = append(order, s.SessionID)
						}
						orphans[s.SessionID]++
					}
				}
				labels[s.SessionID] = s.Label
				ts = append(ts, got...)
			}
			w := cmd.OutOrStdout()
			switch {
			case asJSON:
				type entry struct {
					SessionID   string `json:"session_id"`
					BlockID     string `json:"block_id"`
					State       string `json:"state"`
					Direction   string `json:"direction"`
					Client      string `json:"client,omitempty"`
					ClientLabel string `json:"client_label,omitempty"`
					Listen      string `json:"listen,omitempty"`
					Connect     string `json:"connect,omitempty"`
					Connections int    `json:"connections"`
				}
				out := []entry{}
				for _, t := range ts {
					dir, _ := t.direction()
					listen, connect := t.ends()
					out = append(out, entry{t.SessionID, t.BlockID, t.state, dir, t.client, t.clientLabel, listen, connect, t.Info.Connections})
				}
				if err := printJSON(w, map[string]any{"forwards": out}); err != nil {
					return err
				}
			case quiet:
				for _, t := range ts {
					fmt.Fprintln(w, t.BlockID)
				}
			default:
				head := "STATE\tID\tDIRECTION\tCLIENT\tLISTEN\tCONNECT\tCONNS"
				if sc.showSession {
					head = "SESSION\t" + head
				}
				var rows [][]string
				for _, t := range ts {
					id := t.BlockID
					if short {
						id = shortID(id)
					}
					_, dir := t.direction()
					listen, connect := t.ends()
					row := []string{t.state, id, dir, dash(t.clientLabel), dash(listen), dash(connect), strconv.Itoa(t.Info.Connections)}
					if sc.showSession {
						row = append([]string{labels[t.SessionID]}, row...)
					}
					rows = append(rows, row)
				}
				table(w, head, rows)
			}
			for _, sid := range order {
				n := orphans[sid]
				what, verb, them := "1 forward", "has", "it"
				if n != 1 {
					what, verb, them = strconv.Itoa(n)+" forwards", "have", "them"
				}
				if sc.showSession {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s in session %s %s no client; close %s with nemo forward close --orphaned -s %s\n", what, labels[sid], verb, them, labels[sid])
				} else {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s %s no client; close %s with nemo forward close --orphaned\n", what, verb, them)
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&session, "session", "s", "", "list the forwards of session `SESSION`")
	f.BoolVarP(&all, "all", "A", false, "list the forwards of every session")
	f.BoolVar(&asJSON, "json", false, "print the forwards as JSON")
	f.BoolVarP(&quiet, "quiet", "q", false, "print only IDs, one per line")
	f.BoolVar(&short, "short", true, "print short IDs; --short=false prints them whole")
	return cmd
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func newForwardCloseCmd(g *globals) *cobra.Command {
	var session string
	var orphaned, all bool
	cmd := &cobra.Command{
		Use:   "close [FORWARD...]",
		Short: "Close forwards",
		Long: `Close forwards, named by the IDs nemo forward ls shows, or with --orphaned
every orphaned forward of the session, or with --all every forward in it.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if (len(args) == 0) == !(orphaned || all) || (len(args) > 0 && (orphaned || all)) {
				return usageErr("give forwards to close, or --orphaned or --all")
			}
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			c, err := g.dial(ctx, true)
			if err != nil {
				return err
			}
			defer c.Close()
			sid, err := resolveSession(ctx, c, session)
			if err != nil {
				return err
			}
			if err := attach(ctx, c, sid); err != nil {
				return err
			}
			var ids []string
			if len(args) > 0 {
				for _, a := range args {
					r, err := resolve(ctx, c, []string{"block"}, a, sid)
					if err != nil {
						return err
					}
					if r.Status != "resolved" {
						return r.failure("block")
					}
					ids = append(ids, r.Target.BlockID)
				}
			} else {
				ts, err := sessionTunnels(ctx, c, sid)
				if err != nil {
					return err
				}
				for _, t := range ts {
					if all || t.state == "orphaned" {
						ids = append(ids, t.BlockID)
					}
				}
			}
			for _, id := range ids {
				if err := c.Call(ctx, "block.close", map[string]any{"session_id": sid, "block_id": id}, nil); err != nil {
					return err
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&session, "session", "s", "", "use session `SESSION`")
	f.BoolVar(&orphaned, "orphaned", false, "close every orphaned forward of the session")
	f.BoolVar(&all, "all", false, "close every forward of the session")
	return cmd
}
