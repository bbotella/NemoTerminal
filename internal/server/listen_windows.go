// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

func (s *Server) Listen() error {
	path := s.endpoint.Address
	ln, err := localipc.Listen(path)
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if c, e := localipc.Dial(ctx, path); e == nil {
			c.Close()
			return fmt.Errorf("%w at %s", ErrAlreadyRunning, s.endpoint)
		}
		return err
	}
	s.ln = ln
	return nil
}
func localPrincipal(c net.Conn) (Principal, error) {
	sid, pid, err := localipc.Client(c)
	if err != nil {
		return Principal{}, err
	}
	if sid == "" {
		return Principal{}, errors.New("missing named pipe identity")
	}
	return Principal{Kind: "windows_peer", Transport: localipc.Transport, Display: sid, SID: sid, UID: os.Getuid(), GID: os.Getgid(), PID: pid}, nil
}
