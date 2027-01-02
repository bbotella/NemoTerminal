// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

func watchResize(ch chan os.Signal) func() {
	done := make(chan struct{})
	go func() {
		defer close(ch)
		w, h, _ := term.GetSize(int(os.Stdout.Fd()))
		tick := time.NewTicker(120 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				x, y, e := term.GetSize(int(os.Stdout.Fd()))
				if e == nil && (x != w || y != h) {
					w, h = x, y
					select {
					case ch <- nil:
					default:
					}
				}
			}
		}
	}()
	return func() { close(done) }
}
func heapSignal(chan os.Signal) bool { return false }

var restrictToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// An elevated caller may run an explicit foreground server. A background
// launch must always drop administrator groups, privileges and integrity.
func backgroundToken() (windows.Token, error) {
	var current windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &current); err != nil {
		return 0, err
	}
	defer current.Close()
	if !current.IsElevated() {
		return 0, nil
	}
	if linked, err := current.GetLinkedToken(); err == nil {
		if !linked.IsElevated() {
			return linked, nil
		}
		linked.Close()
	}
	// Service and CI accounts may lack a linked interactive token.
	var disable []windows.SIDAndAttributes
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{windows.WinBuiltinAdministratorsSid, windows.WinBuiltinPowerUsersSid, windows.WinBuiltinBackupOperatorsSid} {
		sid, err := windows.CreateWellKnownSid(kind)
		if err != nil {
			return 0, err
		}
		disable = append(disable, windows.SIDAndAttributes{Sid: sid})
	}
	var restricted windows.Token
	const disableMaxPrivilege = 1
	ok, _, err := restrictToken.Call(uintptr(current), disableMaxPrivilege, uintptr(len(disable)), uintptr(unsafe.Pointer(&disable[0])), 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted)))
	if ok == 0 {
		return 0, fmt.Errorf("restricting account privileges: %w", err)
	}
	medium, err := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err == nil {
		label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
		err = windows.SetTokenInformation(restricted, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size())
	}
	if err != nil {
		restricted.Close()
		return 0, fmt.Errorf("setting medium integrity: %w", err)
	}
	// Service logons can have Administrators as the default owner and
	// sole non-system ACL entry. That group is deny-only in the child.
	// Give newly created objects a private owner and default DACL.
	if err := accountDefaults(restricted); err != nil {
		restricted.Close()
		return 0, fmt.Errorf("setting account defaults: %w", err)
	}
	return restricted, nil
}

func accountDescriptor(token windows.Token) (*windows.SECURITY_DESCRIPTOR, error) {
	u, e := token.GetTokenUser()
	if e != nil {
		return nil, e
	}
	sid := u.User.Sid.String()
	return windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;GA;;;SY)(A;;GA;;;" + sid + ")")
}
func accountDefaults(token windows.Token) error {
	sd, err := accountDescriptor(token)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if err = windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner))); err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&acl)), uint32(unsafe.Sizeof(acl)))
}

func launchDetached(cmd *exec.Cmd) error {
	token, err := backgroundToken()
	if err != nil {
		return fmt.Errorf("creating a non-administrator server token: %w", err)
	}
	if token != 0 {
		defer token.Close()
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW, Token: syscall.Token(token)}
	if token != 0 {
		sd, e := accountDescriptor(token)
		if e != nil {
			return e
		}
		defer runtime.KeepAlive(sd)
		attr := &syscall.SecurityAttributes{SecurityDescriptor: uintptr(unsafe.Pointer(sd))}
		attr.Length = uint32(unsafe.Sizeof(*attr))
		cmd.SysProcAttr.ProcessAttributes = attr
		cmd.SysProcAttr.ThreadAttributes = attr
	}
	return cmd.Start()
}
