// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"errors"
	"os/exec"
	"syscall"
)

func detachSSH(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
func privateDir(string) error {
	return errors.New("this SSH forward requires Unix stream-local sockets")
}
