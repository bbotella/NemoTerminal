// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import "github.com/bbotella/NemoTerminal/pkg/clientcore"

// Binding keys are written "mods+key", joined into sequences with ">" and
// optionally prefixed by "mode/" (KEY-NOTATION-001, KEY-SEQ-001,
// KEY-MODE-001). The notation lives in clientcore, which the terminal UI's
// client configuration shares (ARCH-BOUNDARY-002).

// ParsedKey is a parsed binding key.
type ParsedKey = clientcore.ParsedBinding

// ParseKey parses a binding key such as "shift+cmd+d", "ctrl+b>c" or
// "resize/left".
func ParseKey(s string) (ParsedKey, error) { return clientcore.ParseBinding(s) }

// ValidModeName reports whether name is a valid mode name (KEY-MODE-001).
func ValidModeName(name string) bool { return clientcore.ValidModeName(name) }

func modeNameError(name string) error { return clientcore.ModeNameError(name) }

func normalizeKey(s string) (string, error) { return clientcore.NormalizeKey(s) }
