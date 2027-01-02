// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"testing"
	"time"
)

// covers: PLUG-QUESTION-001
func TestPromptBudget(t *testing.T) {
	c := &Config{}
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, done := c.startRun(parent, 90*time.Millisecond)
	defer done()
	resume := pauseForAnswer(ctx)
	select {
	case <-time.After(150 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal("answer charged to script")
	}
	resume()
	select {
	case <-ctx.Done():
		if ctx.Err() != context.DeadlineExceeded {
			t.Fatal(ctx.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("budget did not resume")
	}
	ctx, closeRun := c.startRun(parent, time.Hour)
	defer closeRun()
	resume = pauseForAnswer(ctx)
	cancel()
	if ctx.Err() != context.Canceled {
		t.Fatal("waiting ignored parent cancellation")
	}
	resume()
}
