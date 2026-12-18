// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: CLI-CONN-003
func TestSocketPathTooLong(t *testing.T) {
	max := MaxSocketPath()
	ok := "/" + strings.Repeat("a", max-1)
	if err := CheckSocketPath(ok); err != nil {
		t.Errorf("%d bytes: %v", len(ok), err)
	}
	long := ok + "b"
	err := CheckSocketPath(long)
	if !errors.Is(err, ErrSocketPathTooLong) || !strings.Contains(err.Error(), long) {
		t.Fatalf("%d bytes: %v", len(long), err)
	}
	// Dial gives up at once rather than at its deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := Dial(ctx, Endpoint{Network: "unix", Address: long}, proto.ClientInfo{}); !errors.Is(err, ErrSocketPathTooLong) {
		t.Errorf("Dial: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Dial took %v", d)
	}
}
