// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"

	"github.com/bbotella/NemoTerminal/internal/wintrust"
	"golang.org/x/sys/windows"
)

const executableExt = ".exe"

func ownAgentDir(path string, _ os.FileInfo) bool { return installed(path, true) }
func installed(path string, dir bool) bool {
	st, err := os.Lstat(path)
	if err != nil || st.IsDir() != dir || !dir && !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && wintrust.Check(sd, windows.SE_FILE_OBJECT, user.User.Sid) == nil
}
