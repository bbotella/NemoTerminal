// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import "github.com/bbotella/NemoTerminal/internal/darwinproc"

func init() { prepareServerProcess = darwinproc.EnableDownloads }
