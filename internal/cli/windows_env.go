// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"os"
	"strings"
)

// Detached servers must not inherit unrelated application credentials.
func passWindowsVar(k string) bool {
	switch k {
	case "ALLUSERSPROFILE", "APPDATA", "COMMONPROGRAMFILES", "COMMONPROGRAMFILES(X86)", "COMMONPROGRAMW6432", "COMPUTERNAME", "COMSPEC", "HOMEDRIVE", "HOMEPATH", "HOMESHARE", "LOCALAPPDATA", "LOGONSERVER", "NUMBER_OF_PROCESSORS", "ONEDRIVE", "OS", "PATH", "PATHEXT", "PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER", "PROCESSOR_LEVEL", "PROCESSOR_REVISION", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432", "PSMODULEPATH", "PUBLIC", "SYSTEMDRIVE", "SYSTEMROOT", "TEMP", "TMP", "USERDOMAIN", "USERDOMAIN_ROAMINGPROFILE", "USERNAME", "USERPROFILE", "WINDIR", "LANG", "LANGUAGE", "JAVA_HOME", "GOPATH", "GOROOT", "CARGO_HOME", "RUSTUP_HOME", "DOTNET_ROOT", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "GOMAXPROCS":
		return true
	}
	for _, prefix := range []string{"NEMO_", "REX_", "XDG_", "LC_"} {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func extraVariables(args []string) ([]string, error) {
	var extra []string
	for _, arg := range args {
		k, v, ok := strings.Cut(arg, "=")
		if k == "" || strings.ContainsAny(k, "\r\n\x00") {
			return nil, fmt.Errorf("invalid --env name")
		}
		if !ok {
			v, ok = os.LookupEnv(k)
			if !ok {
				return nil, fmt.Errorf("--env %s is not set", k)
			}
		}
		extra = append(extra, k+"="+v)
	}
	return extra, nil
}
