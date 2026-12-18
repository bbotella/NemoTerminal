// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "errors"

// agentTunnelPath is where the ssh_agent tunnel of a session listens.
func (s *Server) agentTunnelPath(sessionID string) (string, error) {
	return "", errors.New("ssh_agent tunnels are not supported yet")
}

// agentTunnelClosed puts a session's terminals back on the server's own
// agent.
func (s *Server) agentTunnelClosed(t *tunnelBlock) {}
