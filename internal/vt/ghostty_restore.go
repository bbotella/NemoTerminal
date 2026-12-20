// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package vt

import (
	"go.mitchellh.com/libghostty"
)

// RestoreNativeSnapshot builds a terminal from a snapshot in libghostty-vt's
// own format, as a client of rex.data.terminal.v1 does with the stream's
// first message (DATA-TERM-001). Output written to it afterwards continues
// where the snapshot stopped, even inside a sequence. It is a viewer: it
// sends no replies and runs no handlers.
func RestoreNativeSnapshot(b []byte) (Terminal, error) {
	return RestoreNativeSnapshotWith(b, Options{})
}

// RestoreNativeSnapshotWith is RestoreNativeSnapshot, calling o.OnTitle
// and o.OnBell as the output written to it sets the title or rings the
// bell. The other options are the snapshot's.
func RestoreNativeSnapshotWith(b []byte, o Options) (Terminal, error) {
	d, err := libghostty.NewSnapshotDecoderBytesCopy(b)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	t, err := d.Decode()
	if err != nil {
		return nil, err
	}
	g := &ghosttyTerm{t: t, replies: newReplyQueue(nil), stop: make(chan struct{})}
	g.title, _ = t.Title()
	t.SetEffectTitleChanged(func(t *libghostty.Terminal) {
		g.title, _ = t.Title() // inside Write, with g.mu held
		if o.OnTitle != nil {
			o.OnTitle(g.title)
		}
	})
	t.SetEffectBell(func(*libghostty.Terminal) {
		if o.OnBell != nil {
			o.OnBell()
		}
	})
	return g, nil
}
