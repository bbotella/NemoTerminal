// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package clientcore

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func detachSSH(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// privateDir makes dir, or accepts it, only as a directory of this user
// that no one else can enter: a forward socket elsewhere could be swapped
// for another listener.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.IsDir() || !ok:
		return fmt.Errorf("%s must be a directory of yours that only you can use; it is %v", dir, fi.Mode())
	case int(st.Uid) != os.Getuid():
		return fmt.Errorf("%s must be a directory of yours that only you can use; it belongs to uid %d", dir, st.Uid)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s must be a directory that only you can use (mode 0700); it is %v", dir, fi.Mode())
	}
	return nil
}
