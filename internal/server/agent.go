// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// agentLinks keeps the symbolic links that give every terminal its own
// SSH_AUTH_SOCK (FWD-AGENT-001..004). In the server's agent directory:
//
//	ambient  a file naming the server's own agent socket, when it has one
//	s-ID12   a session's link: to that agent, or to the session's tunnel;
//	         without an agent, only while a tunnel holds it
//	t-ID12   a terminal's link: to its session's s- link
//	f-ID12   a session's ssh_agent tunnel socket
//
// ID12 is the last 12 characters of the session or block ID. A nil
// *agentLinks (no runtime directory) does nothing.
type agentLinks struct {
	dir     string
	ambient string // the server's own agent, "" when it has none

	mu       sync.Mutex
	sessions map[string]bool // sessions with an s- link; true while a tunnel holds it
}

// agentDir is where a server keeps its links: a directory named by the
// start of the hash of its endpoint, under the runtime directory.
func agentDir(runtimeDir, endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return filepath.Join(runtimeDir, "agent", hex.EncodeToString(sum[:4]))
}

// newAgentLinks makes the agent directory afresh, once the server holds
// its socket (FWD-AGENT-001).
func newAgentLinks(runtimeDir, endpoint, ambient string) (*agentLinks, error) {
	dir := agentDir(runtimeDir, endpoint)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The directory itself, not something a link leads to, and the
	// account's own.
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s must be a directory of this account's", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	// Links and sockets of an earlier run are stale: this server holds
	// the endpoint now.
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "s-") || strings.HasPrefix(n, "t-") || strings.HasPrefix(n, "f-") || n == "ambient" {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
	// An agent reached through this server's own links would lead back
	// to itself.
	if ambient != "" && filepath.Dir(filepath.Clean(ambient)) == dir {
		ambient = ""
	}
	if ambient != "" {
		if err := os.WriteFile(filepath.Join(dir, "ambient"), []byte(ambient), 0o600); err != nil {
			return nil, err
		}
	}
	return &agentLinks{dir: dir, ambient: ambient, sessions: map[string]bool{}}, nil
}

func idTail(id string) string {
	if len(id) > 12 {
		return id[len(id)-12:]
	}
	return id
}

func (a *agentLinks) sessionLink(sid string) string {
	return filepath.Join(a.dir, "s-"+idTail(sid))
}

func (a *agentLinks) tunnelSocket(sid string) string {
	return filepath.Join(a.dir, "f-"+idTail(sid))
}

func (a *agentLinks) termLink(bid string) string {
	return filepath.Join(a.dir, "t-"+idTail(bid))
}

// relink points link at target, replacing what was there in one step.
func relink(link, target string) error {
	tmp := link + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// session makes the session's link to the server's agent if it has none;
// without that agent the link waits for a tunnel. Called with a.mu held.
func (a *agentLinks) session(sid string) string {
	link := a.sessionLink(sid)
	if _, ok := a.sessions[sid]; !ok {
		a.sessions[sid] = false
		if a.ambient != "" {
			_ = relink(link, a.ambient)
		}
	}
	return link
}

// terminal links a terminal of session sid and returns its SSH_AUTH_SOCK
// (FWD-AGENT-001).
func (a *agentLinks) terminal(bid, sid string) string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	link := a.termLink(bid)
	_ = relink(link, a.session(sid))
	return link
}

// terminalGone removes a closed terminal's link.
func (a *agentLinks) terminalGone(bid string) {
	if a == nil {
		return
	}
	_ = os.Remove(a.termLink(bid))
}

// terminalMoved points a terminal at its new session's link
// (FWD-AGENT-003).
func (a *agentLinks) terminalMoved(bid, sid string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := os.Lstat(a.termLink(bid)); err != nil {
		return
	}
	_ = relink(a.termLink(bid), a.session(sid))
}

// sessionGone removes a destroyed session's link.
func (a *agentLinks) sessionGone(sid string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sid)
	_ = os.Remove(a.sessionLink(sid))
}

// tunnelOpened sends the session's terminals to its tunnel
// (FWD-AGENT-002).
func (a *agentLinks) tunnelOpened(sid string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.session(sid)
	a.sessions[sid] = true
	_ = relink(a.sessionLink(sid), a.tunnelSocket(sid))
}

// tunnelClosed sends them back to the server's own agent.
func (a *agentLinks) tunnelClosed(sid string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.sessions[sid] {
		return
	}
	a.sessions[sid] = false
	if a.ambient != "" {
		_ = relink(a.sessionLink(sid), a.ambient)
	} else {
		_ = os.Remove(a.sessionLink(sid))
	}
}

// remove takes the whole directory away when the server stops.
func (a *agentLinks) remove() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = os.RemoveAll(a.dir)
}

// agentTunnelPath is where the ssh_agent tunnel of a session listens.
func (s *Server) agentTunnelPath(sessionID string) (string, error) {
	if s.agent == nil {
		return "", errors.New("ssh_agent tunnels need the server's runtime directory")
	}
	return s.agent.tunnelSocket(sessionID), nil
}

// agentTunnelOpened and agentTunnelClosed move a session's terminals
// between its tunnel and the server's own agent.
func (s *Server) agentTunnelOpened(t *tunnelBlock) {
	if s.agent != nil {
		s.agent.tunnelOpened(t.agentSession)
	}
}

func (s *Server) agentTunnelClosed(t *tunnelBlock) {
	if s.agent != nil {
		s.agent.tunnelClosed(t.agentSession)
	}
}
