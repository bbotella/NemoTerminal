// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package devicepolicy

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/wintrust"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	maxPolicyBytes = 1 << 20
	adminKey       = `SOFTWARE\Policies\Superlogical\Rex`
	adminValue     = "RexDevicePolicy"
)

func trustedSD(sd *windows.SECURITY_DESCRIPTOR, typ windows.SE_OBJECT_TYPE) error {
	return wintrust.Check(sd, typ, nil)
}

func trustedHandle(h windows.Handle, typ windows.SE_OBJECT_TYPE) error {
	sd, err := windows.GetSecurityInfo(h, typ, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return trustedSD(sd, typ)
}

func (s source) failure(err error) source {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		s.store.State = "absent"
	} else {
		s.err = err
	}
	return s
}

// Open the object itself, refuse reparse points and hold the directory
// without delete sharing until the data has been read from the checked file.
func policyObject(path string, dir bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if dir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		windows.CloseHandle(h)
		return nil, errors.New("invalid policy object or reparse point")
	}
	return os.NewFile(uintptr(h), path), nil
}

func readFile(path string) source {
	s := source{store: Store{Kind: "file", Location: path}}
	d, err := policyObject(filepath.Dir(path), true)
	if err != nil {
		return s.failure(err)
	}
	defer d.Close()
	f, err := policyObject(path, false)
	if err != nil {
		return s.failure(err)
	}
	defer f.Close()
	for _, obj := range []*os.File{d, f} {
		if err := trustedHandle(windows.Handle(obj.Fd()), windows.SE_FILE_OBJECT); err != nil {
			s.err = err
			return s
		}
	}
	s.data, s.err = io.ReadAll(io.LimitReader(f, maxPolicyBytes+1))
	if len(s.data) > maxPolicyBytes {
		s.err = errors.New("policy exceeds 1 MiB")
	}
	return s
}

func readRegistry() source {
	s := source{store: Store{Kind: "registry", Location: `HKLM\` + adminKey + `\` + adminValue}}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, adminKey, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return s.failure(err)
	}
	defer k.Close()
	size, kind, err := k.GetValue(adminValue, nil)
	if err != nil {
		return s.failure(err)
	}
	if size > 2*(maxPolicyBytes+1) {
		s.err = errors.New("policy exceeds 1 MiB")
		return s
	}
	if err = trustedHandle(windows.Handle(k), windows.SE_REGISTRY_KEY); err != nil {
		s.err = err
		return s
	}
	var value string
	switch kind {
	case registry.SZ:
		value, _, s.err = k.GetStringValue(adminValue)
	case registry.MULTI_SZ:
		var lines []string
		lines, _, s.err = k.GetStringsValue(adminValue)
		value = strings.Join(lines, "\n")
	default:
		s.err = fmt.Errorf("expected REG_SZ or REG_MULTI_SZ, found %d", kind)
	}
	s.data = []byte(value)
	if len(s.data) > maxPolicyBytes {
		s.err = errors.New("policy exceeds 1 MiB")
	}
	return s
}

func Read(version string) Report {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	f := source{store: Store{Kind: "file", Location: "Program Files"}, err: err}
	if err == nil {
		f = readFile(filepath.Join(root, "Rex", "device-policy.jsonc"))
	}
	return merge(version, []source{f, readRegistry()})
}
