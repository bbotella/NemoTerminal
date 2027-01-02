// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package wintrust

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func adminSID(sid *windows.SID) bool {
	if sid == nil || !sid.IsValid() {
		return false
	}
	return sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
		sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" // TrustedInstaller
}

// Check accepts only administrators and, for personal helper files, the
// optional account. Reject even an unfamiliar allow entry.
func Check(sd *windows.SECURITY_DESCRIPTOR, typ windows.SE_OBJECT_TYPE, account *windows.SID) error {
	return checkAccess(sd, typ, account, false)
}

// Private also rejects read permissions for anyone outside the account
// and system administrators. Use this for durable enrollment credentials.
func Private(sd *windows.SECURITY_DESCRIPTOR, account *windows.SID) error {
	return checkAccess(sd, windows.SE_FILE_OBJECT, account, true)
}
func checkAccess(sd *windows.SECURITY_DESCRIPTOR, typ windows.SE_OBJECT_TYPE, account *windows.SID, private bool) error {
	trusted := func(s *windows.SID) bool { return adminSID(s) || account != nil && s != nil && account.Equals(s) }
	owner, _, err := sd.Owner()
	if err != nil || !trusted(owner) {
		return errors.New("expected an administrator-owned object")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return errors.New("expected a restricted object ACL")
	}
	write := windows.ACCESS_MASK(windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER)
	if typ == windows.SE_FILE_OBJECT {
		write |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | 0x40 /* FILE_DELETE_CHILD */
	} else {
		write |= windows.KEY_SET_VALUE | windows.KEY_CREATE_SUB_KEY | windows.KEY_CREATE_LINK
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var a *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &a); err != nil {
			return err
		}
		if a.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || a.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if a.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported object ACL")
		}
		// GetAce supplies the variable-length SID inline, starting at SidStart.
		if (a.Mask&write != 0 || private) && !trusted((*windows.SID)(unsafe.Pointer(&a.SidStart))) {
			return errors.New("object may be written by a non-administrator")
		}
	}
	return nil
}
