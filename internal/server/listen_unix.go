// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package server

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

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
