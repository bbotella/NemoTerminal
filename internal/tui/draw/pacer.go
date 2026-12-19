// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package draw

import "time"

// DefaultInterval is the shortest time between frames (TUI-RENDER-002).
const DefaultInterval = 16 * time.Millisecond

// Pacer keeps frames at least Interval apart while changes keep coming;
// a change after a quiet spell is drawn at once.
type Pacer struct {
	Interval time.Duration
	last     time.Time
}

// Request asks to draw at now. It reports whether to draw now; if not,
// wait is how long until a frame is due, and the caller should ask again
// then (once, however many changes arrive meanwhile).
func (p *Pacer) Request(now time.Time) (draw bool, wait time.Duration) {
	iv := p.Interval
	if iv <= 0 {
		iv = DefaultInterval
	}
	if next := p.last.Add(iv); now.Before(next) {
		return false, next.Sub(now)
	}
	return true, 0
}

// Drew records that a frame was drawn at now.
func (p *Pacer) Drew(now time.Time) { p.last = now }
