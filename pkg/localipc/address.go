// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package localipc binds the command channel to the local account.
package localipc

import "strings"

const (
	PipePrefix = `\\.\pipe\`
	Scheme     = "npipe:////./pipe/"
)

// Restrict pipe names to one plain component. Never pass a UNC path, an
// escaped separator or an alternative device namespace to a system call.
func ValidPipe(path string) bool {
	name, ok := strings.CutPrefix(path, PipePrefix)
	if !ok || len(path) > 255 || name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}
