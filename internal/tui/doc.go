// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package tui will hold the full-session terminal UI that nemo attach
// shows without -b (spec/features/021-tui). It is a client: it reaches the
// server only through the wire protocol, and may import only the packages
// ARCH-BOUNDARY-002 allows.
package tui
