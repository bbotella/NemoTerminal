// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package server is the nemo server: it owns the session tree, the terminal
// blocks and the control protocol (spec/features/005-server-core).
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
	"github.com/bbotella/NemoTerminal/internal/persist"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
	"github.com/google/uuid"
)

// Config configures a Server.
type Config struct {
	// NoFS disables server file transfer and local file blocks.
	NoFS bool
	// Listen is the endpoint, "unix://PATH" or a bare path (SRV-LISTEN-002).
	Listen string
	// SocketMode is the socket file mode (default 0600).
	SocketMode os.FileMode
	// StateDir holds persistent state (host ID, snapshots).
	StateDir string
	// ConfigPath is the init.lua path ("" for none).
	ConfigPath string
	// Restore restores saved sessions at start and saves them while
	// running; false (as with --restore=false) does neither (PERSIST-OFF-001).
	Restore bool
	// ResumePolicy decides which programs resume (feature 010); nil
	// trusts nothing.
	ResumePolicy ResumePolicy
	// ExitEmpty stops the server when it has no sessions and no
	// connections (SRV-LIFE-002).
	ExitEmpty bool
	// LostClientTTL is how long a client whose connection dropped stays
	// listed as lost (SRV-CLIENT-004); 0 means the observed 60 seconds.
	LostClientTTL time.Duration
	// Version, Commit and BuiltAt describe the build (SRV-VERSION-001).
	Version, Commit, BuiltAt string
	// Logger receives diagnostics (default: discard).
	Logger *slog.Logger
	// Term is the TERM new panes get (TERM-ENV-001, TI-PICK-002); empty
	// means xterm-256color.
	Term string
	// RuntimeDir holds the per-terminal agent links (FWD-AGENT-001);
	// empty leaves SSH_AUTH_SOCK as inherited and refuses ssh_agent
	// tunnels.
	RuntimeDir string
	// AmbientAgent is the server's own SSH agent socket, "" for none.
	AmbientAgent string
}

// Server is a running nemo server.
type Server struct {
	configuration configState
	pluginConns   sync.Map       // name -> *conn, in-process callbacks only
	pluginBusy    map[string]int // active calls per plugin, under mu
	networks      networks
	programs      programManager
	remotes       map[remoteKey]*remoteSession // active host sessions, under mu
	devicePolicy  devicepolicy.Policy          // guarded by mu
	items         map[string]*itemTransfer     // one-use drag and drop references under mu
	tickets       map[string]*ticket           // data stream tickets; guarded by mu
	undo          map[*conn][]*undoEntry       // each client's undoable closes, newest last; guarded by mu
	idem          idemCache                    // creation replies by idempotency key; its own lock
	cfg           Config
	log           *slog.Logger
	endpoint      clientcore.Endpoint
	agent         *agentLinks // nil without a runtime directory; set by Listen
	instanceID    string
	hostID        string
	startedAt     time.Time
	configHash    string
	account       string

	mu             sync.Mutex
	sessions       []*Session
	reservedBlocks int          // blocks in layouts under construction, under mu
	activeStreams  atomic.Int64 // data connections of all kinds
	layout         layoutState  // focus history (layout_ops.go)

	// Session restore (snapshot.go).
	snapDir    string
	saveCh     chan struct{}
	saveMu     sync.Mutex
	generation int64
	finalSave  bool
	// pendingResumes are restored programs to start once the in-flight
	// marks are saved (resume.go).
	pendingResumes []*pendingResume
	restoreDup     func(kind, id string) bool // during restore only
	conns          map[*conn]bool
	hostStore      hostStore // the host list's lock and last hash (hosts.go)
	stopping       bool

	ln       net.Listener
	httpSrv  *http.Server
	stopOnce sync.Once
	stopped  chan struct{}
}

// New prepares a server; Serve starts it.
func New(cfg Config) (*Server, error) {
	if cfg.SocketMode == 0 {
		cfg.SocketMode = 0o600
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	if cfg.LostClientTTL <= 0 {
		cfg.LostClientTTL = 60 * time.Second
	}
	ep, err := clientcore.ParseEndpoint(cfg.Listen)
	if err != nil {
		return nil, err
	}
	if ep.Network != "unix" {
		return nil, fmt.Errorf("listening requires a local Unix socket")
	}
	s := &Server{
		devicePolicy: devicepolicy.Read(cfg.Version).Policy,
		cfg:          cfg,
		log:          cfg.Logger,
		endpoint:     ep,
		instanceID:   uuid.NewString(),
		startedAt:    time.Now().UTC(),
		conns:        map[*conn]bool{},
		stopped:      make(chan struct{}),
	}
	if u, err := user.Current(); err == nil {
		s.account = u.Username
	}
	if s.hostID, err = loadHostID(cfg.StateDir); err != nil {
		return nil, err
	}
	if cfg.Restore && cfg.StateDir != "" {
		s.snapDir = persist.Dir(cfg.StateDir, s.endpoint.String())
		s.saveCh = make(chan struct{}, 1)
	}
	var conf []byte
	if cfg.ConfigPath != "" {
		conf, _ = os.ReadFile(cfg.ConfigPath)
	}
	sum := sha256.Sum256(conf)
	s.configHash = hex.EncodeToString(sum[:])
	s.loadConfig() // read init.lua at start (CFG-FILE-001; zz_config.go)
	s.initHosts()  // the host list's starting hash (hosts.go)
	return s, nil
}

// loadHostID returns the machine's stable host ID, creating it on first use
// (SRV-STATUS-001).
func loadHostID(stateDir string) (string, error) {
	if stateDir == "" {
		return uuid.NewString(), nil
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(stateDir, "host_id")
	if b, err := os.ReadFile(p); err == nil {
		if id := strings.TrimSpace(string(b)); uuid.Validate(id) == nil {
			return id, nil
		}
	}
	id := uuid.NewString()
	return id, os.WriteFile(p, []byte(id+"\n"), 0o600)
}

// ErrAlreadyRunning means another server answers on the socket.
var ErrAlreadyRunning = errors.New("server already running")

// Listen binds the socket (SRV-LISTEN-002). It is separate from Serve so the
// caller can report readiness.
func (s *Server) Listen() error {
	path := s.endpoint.Address
	// CLI-CONN-003: refused before anything is created on disk.
	if err := clientcore.CheckSocketPath(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		return fmt.Errorf("%w at %s", ErrAlreadyRunning, s.endpoint)
	}
	// Only a stale socket is replaced; anything else at the path is an
	// error, never deleted (SRV-LISTEN-002).
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			return fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	// Create the socket without group or other access, so there is no
	// window before the chmod below.
	// The umask is process-wide: a child forked during the bind would
	// inherit it. Listen runs once at startup, before any block exists.
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, s.cfg.SocketMode); err != nil {
		ln.Close()
		return err
	}
	s.ln = ln
	if s.cfg.RuntimeDir != "" {
		a, err := newAgentLinks(s.cfg.RuntimeDir, s.endpoint.String(), s.cfg.AmbientAgent)
		if err != nil {
			s.log.Warn("agent links: terminals keep the server's SSH_AUTH_SOCK", "err", err)
		} else {
			s.agent = a
		}
	}
	return nil
}

// Endpoint is the server's own endpoint.
func (s *Server) Endpoint() clientcore.Endpoint { return s.endpoint }

// Serve answers connections until Stop is called or ctx ends.
func (s *Server) Serve(ctx context.Context) error {
	if s.ln == nil {
		if err := s.Listen(); err != nil {
			return err
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc(proto.ControlPath, s.handleControl)
	mux.HandleFunc(proto.HelpPath, s.handleHelp)
	mux.HandleFunc(proto.DataPath, s.handleData)
	mux.HandleFunc(proto.NetworkPath, s.handleNetwork)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, peerKey{}, c)
		},
	}
	s.mu.Lock()
	if s.stopping { // Stop ran first (SRV-LIFE-001)
		s.mu.Unlock()
		<-s.stopped
		return nil
	}
	s.httpSrv = srv
	s.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
			s.Stop()
		case <-s.stopped:
		}
	}()
	s.loadPrograms(s.configState().current.Load())
	s.restoreSessions()
	s.restorePrograms()
	go s.pollPolicy()
	s.configState().current.Load().ActivateTimers(s.pluginCaller)
	s.log.Info("nemo server ready", "endpoint", s.endpoint.String(), "instance_id", s.instanceID)
	err := srv.Serve(&peerListener{Listener: s.ln, uid: os.Getuid(), log: s.log})
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		<-s.stopped
		return nil
	}
	return err
}

// Stop ends every block, closes listeners and removes the socket
// (SRV-LIFE-001).
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopping = true
		var blocks []*Block
		for _, sess := range s.sessions {
			blocks = append(blocks, sess.allBlocks()...)
		}
		blocks = append(blocks, s.heldBlocks()...) // TREE-UNDO-003
		conns := make([]*conn, 0, len(s.conns))
		for c := range s.conns {
			conns = append(conns, c)
		}
		httpSrv, ln := s.httpSrv, s.ln
		s.finalSave = true
		s.mu.Unlock()
		// The final snapshot is taken before programs end, since ending
		// them closes their blocks (PERSIST-SAVE-001).
		s.saveSnapshot()
		s.mu.Lock()
		s.finalSave = false
		s.mu.Unlock()
		// Closing the listener also ends a Serve that has not set httpSrv.
		if ln != nil {
			_ = ln.Close()
		}
		for _, b := range blocks {
			// The server is going, not the block (DATA-TERM-007).
			b.term.endRexStreams(websocket.StatusGoingAway, reasonCanceled)
			b.end()
		}
		s.stopNetworks()
		s.stopPrograms()
		waitReaped(termsOf(blocks))
		deadline := time.After(5 * time.Second)
	retiring:
		for _, b := range blocks {
			if b.remote != nil {
				select {
				case <-b.remote.retired:
				case <-deadline:
					break retiring
				}
			}
		}
		for _, c := range conns {
			c.closeNow()
		}
		if httpSrv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = httpSrv.Shutdown(ctx)
			cancel()
		}
		_ = os.Remove(s.endpoint.Address)
		s.agent.remove()
		s.configuration.mu.Lock()
		s.configuration.closed = true
		cfg, last := s.configuration.good, s.configuration.last
		s.configuration.mu.Unlock()
		if cfg != nil {
			cfg.Close()
		}
		if last != nil && last != cfg {
			last.Close()
		}
		close(s.stopped)
	})
}

// maybeExitEmpty implements SRV-LIFE-002. Call without s.mu held.
func (s *Server) maybeExitEmpty() {
	if !s.cfg.ExitEmpty {
		return
	}
	s.mu.Lock()
	empty := len(s.sessions) == 0 && len(s.conns) == 0
	s.mu.Unlock()
	if empty {
		go s.Stop()
	}
}

func (s *Server) handleHelp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(helpJSON())
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// isStopping reports whether Stop has begun.
func (s *Server) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

// The active listener is local and remains available under every policy.
// Refresh decisions without holding the tree lock during filesystem I/O.
func (s *Server) pollPolicy() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-tick.C:
			next := devicepolicy.Read(s.cfg.Version)
			s.applyDevicePolicy(next.Policy)
		}
	}
}

// Revoke already-open hosts as well as future dials. Do not remove
// proxies or their saved identities. A later permitted call can reconnect.
func (s *Server) applyDevicePolicy(policy devicepolicy.Policy) {
	var closePeers []*clientcore.Conn
	s.mu.Lock()
	s.devicePolicy = policy
	if !policy.Remote.Allowed || !policy.Pairing.Allowed {
		for _, g := range s.remotes {
			g.guests = nil
		}
	}
	if !policy.Remote.Allowed {
		for _, g := range s.remotes {
			if g.client != nil {
				closePeers = append(closePeers, g.client)
				g.client = nil
			}
			for _, b := range g.blocks {
				b.remote.dropStreams(nil)
			}
		}
	}
	s.mu.Unlock()
	if !policy.Remote.Allowed || !policy.NetworkPlugins.Allowed {
		s.stopNetworks()
	}
	for _, c := range closePeers {
		_ = c.Close()
	}
}
