// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"
)

// covers: DATA-TERM-003
func TestPacer(t *testing.T) {
	var p pacer
	if p.wait() != 0 {
		t.Fatal("a new connection waits")
	}
	// Small batches, such as echoes, go at once up to the burst.
	for i := 0; i < smallBurst-1; i++ {
		p.sent(1)
		if w := p.wait(); w != 0 {
			t.Fatalf("small batch %d waits %v", i+1, w)
		}
	}
	p.sent(1)
	if w := p.wait(); w <= 0 || w > outputInterval {
		t.Fatalf("after %d small batches the wait is %v", smallBurst, w)
	}
	// A large batch holds the next back for the interval.
	var q pacer
	q.sent(bigBatch)
	if w := q.wait(); w <= outputInterval/2 || w > outputInterval {
		t.Fatalf("after a large batch the wait is %v", w)
	}
	time.Sleep(outputInterval + time.Millisecond)
	if w := q.wait(); w != 0 {
		t.Fatalf("after the interval the wait is %v", w)
	}
	// Small batches that add up to a large one are held too.
	var r pacer
	r.sent(bigBatch - 1)
	if w := r.wait(); w != 0 {
		t.Fatalf("after one small batch the wait is %v", w)
	}
	r.sent(1)
	if w := r.wait(); w <= 0 {
		t.Fatal("small batches adding up to a large one are not held")
	}
	// A new interval gives a new burst.
	time.Sleep(outputInterval + time.Millisecond)
	p.sent(1)
	if w := p.wait(); w != 0 {
		t.Fatalf("a small batch in a new interval waits %v", w)
	}
}
