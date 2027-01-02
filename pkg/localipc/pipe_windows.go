// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package localipc

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Network is the address scheme. The API uses a different transport name.
const Network = "npipe"
const Transport = "named_pipe"

func identity() (string, error) {
	info, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return info.User.Sid.String(), nil
}

func Address(dir string) string {
	sid, err := identity()
	if err != nil {
		return ""
	}
	name := PipePrefix + "nemo-" + sid
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir))))
		name += fmt.Sprintf("-%x", sum[:12])
	}
	return name
}

func Listen(path string) (net.Listener, error) {
	if !ValidPipe(path) {
		return nil, errors.New("invalid local pipe name")
	}
	sid, err := identity()
	if err != nil {
		return nil, err
	}
	// go-winio reserves the first instance and sets FILE_PIPE_REJECT_REMOTE_CLIENTS.
	return winio.ListenPipe(path, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;GA;;;" + sid + ")",
		InputBufferSize:    65536, OutputBufferSize: 65536,
	})
}

// Check both directions before exchanging data. A predictable pipe name
// does not prove that the listener was created by this account.
func checkPeer(c net.Conn, getPID func(windows.Handle, *uint32) error) (string, int, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return "", 0, errors.New("expected a Windows pipe")
	}
	var pid uint32
	if err := getPID(windows.Handle(f.Fd()), &pid); err != nil {
		return "", 0, err
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", 0, err
	}
	defer windows.CloseHandle(h)
	var token windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
		return "", 0, err
	}
	defer token.Close()
	other, err := token.GetTokenUser()
	if err != nil {
		return "", 0, err
	}
	sid, err := identity()
	if err != nil || sid != other.User.Sid.String() {
		return "", 0, errors.New("pipe belongs to another account")
	}
	return sid, int(pid), nil
}

func Client(c net.Conn) (string, int, error) {
	return checkPeer(c, windows.GetNamedPipeClientProcessId)
}

func Dial(ctx context.Context, path string) (net.Conn, error) {
	if !ValidPipe(path) {
		return nil, errors.New("expected a local named pipe")
	}
	// A Rex server checks the calling SID when opening the WebSocket.
	// The winio default makes the client anonymous. Identification lets the
	// server query that identity but not execute operations on its behalf.
	c, err := winio.DialPipeAccessImpLevel(ctx, path, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, err
	}
	if _, _, err := checkPeer(c, windows.GetNamedPipeServerProcessId); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}
