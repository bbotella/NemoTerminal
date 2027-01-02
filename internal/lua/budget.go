// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"time"
)

// A human prompt has its own wall-clock timeout. Keeping the caller's
// cancellation chain alive here lets a close, reload or move interrupt it.
// Only the owning coroutine stops and restarts the script timer, so no
// other thread reads or writes its expiry.
type scriptBudget struct {
	context.Context
	timer   *time.Timer
	expires time.Time
}

func newBudget(parent context.Context, d time.Duration) (*scriptBudget, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	b := &scriptBudget{Context: ctx, expires: time.Now().Add(d)}
	b.timer = time.AfterFunc(d, func() { cancel(context.DeadlineExceeded) })
	return b, func() { b.timer.Stop(); cancel(context.Canceled) }
}

func (b *scriptBudget) Err() error {
	if err := b.Context.Err(); err != nil {
		if context.Cause(b.Context) == context.DeadlineExceeded {
			return context.DeadlineExceeded
		}
		return err
	}
	return nil
}

func pauseForAnswer(ctx context.Context) func() {
	b, ok := ctx.(*scriptBudget)
	if !ok || !b.timer.Stop() {
		return func() {}
	}
	remaining := time.Until(b.expires)
	return func() {
		if b.Err() != nil {
			return
		}
		b.expires = time.Now().Add(remaining)
		b.timer.Reset(remaining)
	}
}
