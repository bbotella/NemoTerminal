// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"testing"
)

// Once a block starts closing, no new rex.data.terminal.v1 connection
// registers, even before its engine is gone.
//
// covers: DATA-TERM-007
func TestRexSubscribeAfterEnd(t *testing.T) {
	tb := &termBlock{}
	tb.endRexStreams(closeBlockClosed, reasonBlockClosed)
	if _, _, err := tb.subscribeRex(nil, 1); !errors.Is(err, errBlockEnded) {
		t.Fatalf("subscribeRex after the end: %v, want errBlockEnded", err)
	}
}
