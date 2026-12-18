// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"math/rand"
	"reflect"
	"testing"
)

// randomOutput mixes text, UTF-8 (whole, cut and broken), escape and
// control sequences, OSC strings, CAN and SUB.
func randomOutput(r *rand.Rand, n int) []byte {
	pieces := [][]byte{
		[]byte("hello world "), []byte("\r\n"), []byte("é"), []byte("€"), []byte("😀"),
		{0xe2, 0x82}, {0x82, 0x82, 0x82, 0x82, 0x82}, {0xf0}, {0xc3},
		[]byte("\x1b[31m"), []byte("\x1b[0m"), []byte("\x1b]0;title\x07"), []byte("\x1b]7;file:///x\x1b\\"),
		[]byte("\x1b]2;t"), []byte("\x1bP1$r"), []byte("\x1b\\"), []byte("\x1bc"), []byte("\x1b(B"),
		{0x18}, {0x1a}, {0x1b}, {0x07}, []byte("]52;c;aGk=\x07"), []byte("\x1b]133;A\x1b\\"),
	}
	var out []byte
	for len(out) < n {
		out = append(out, pieces[r.Intn(len(pieces))]...)
	}
	return out
}

// The fast paths give the same state and events as stepping byte by byte.
func TestScannersFastPath(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for round := 0; round < 3000; round++ {
		data := randomOutput(r, 1+r.Intn(400))
		var fast, slow escTracker
		var fsc, ssc oscScanner
		var fev, sev []scanEvent
		for p := data; len(p) > 0; {
			n := 1 + r.Intn(len(p))
			fast.Feed(p[:n])
			fsc.scan(p[:n], func(e scanEvent) { fev = append(fev, e) })
			for _, b := range p[:n] {
				slow.step(b)
				ssc.scanSlow([]byte{b}, func(e scanEvent) { sev = append(sev, e) })
			}
			if fast != slow {
				t.Fatalf("round %d: escTracker %+v, stepping gives %+v, after %q", round, fast, slow, data[:len(data)-len(p)+n])
			}
			p = p[n:]
		}
		if !reflect.DeepEqual(fev, sev) || fsc.state != ssc.state {
			t.Fatalf("round %d: oscScanner events %v state %d, stepping gives %v state %d, for %q", round, fev, fsc.state, sev, ssc.state, data)
		}
	}
}

// scanSlow is scan without the fast path, one byte at a time.
func (sc *oscScanner) scanSlow(p []byte, emit func(scanEvent)) {
	for _, c := range p {
		if sc.state == scGround {
			if c == 0x1b {
				sc.state = scEsc
			}
			continue
		}
		sc.scan([]byte{c}, emit)
	}
}
