// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package privatefile

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/bbotella/NemoTerminal/internal/wintrust"
	"golang.org/x/sys/windows"
)

func makePrivateDir(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := u.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;" + sid + ")")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attr := windows.SecurityAttributes{SecurityDescriptor: sd}
	attr.Length = uint32(unsafe.Sizeof(attr))
	err = windows.CreateDirectory(name, &attr)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil
	}
	return err
}
func trusted(path string, st os.FileInfo) bool {
	if st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return false
	}
	sd, e := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return e == nil && wintrust.Private(sd, u.User.Sid) == nil
}
