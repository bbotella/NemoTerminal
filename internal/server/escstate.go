// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "bytes"

// escTracker follows a program's output just far enough to tell whether a
// terminal reading it is between sequences: not inside an escape or control
// sequence, a control string (OSC, DCS, SOS, PM, APC) or a UTF-8 character.
// Only there can rex.data.terminal.v1 put an in-band message into the
// stream without the client's parser taking it as part of something else
// (DATA-TERM-005). It knows nothing of what the sequences mean.
type escTracker struct {
	st   escSt
	utf8 int // continuation bytes still expected in ground
}

type escSt uint8

const (
	stGround    escSt = iota
	stEsc             // after ESC
	stEscInter        // ESC and intermediates
	stCSI             // ESC [ ... until the final byte
	stOSC             // ESC ] ... until BEL or ST
	stString          // DCS, SOS, PM, APC: until ST
	stOSCEsc          // ESC inside an OSC string
	stStringEsc       // ESC inside another control string
)

// Ground reports whether the stream is between sequences.
func (e *escTracker) Ground() bool { return e.st == stGround && e.utf8 == 0 }

// Feed advances over p.
func (e *escTracker) Feed(p []byte) {
	for len(p) > 0 {
		if e.st != stGround {
			e.step(p[0])
			p = p[1:]
			continue
		}
		// Between sequences only ESC starts one; CAN, SUB and the
		// bytes of characters change only the count of continuation
		// bytes still expected. A byte that is not a continuation sets
		// that count whatever it was, so the count after the text is
		// found by stepping from the last such byte.
		k := bytes.IndexByte(p, 0x1b)
		text := p
		if k >= 0 {
			text = p[:k]
		}
		j := len(text) - 1
		for j >= 0 && text[j]&0xc0 == 0x80 && len(text)-j <= 4 {
			j--
		}
		if j < 0 || len(text)-j > 4 {
			j = 0 // a run of continuation bytes: step it all
		}
		for _, b := range text[j:] {
			e.step(b)
		}
		if k < 0 {
			return
		}
		e.step(0x1b)
		p = p[k+1:]
	}
}

// GroundAfter returns the smallest n > 0 such that the stream is between
// sequences after p[:n], or -1 when it is not at any point in p. It does not
// advance the tracker.
func (e *escTracker) GroundAfter(p []byte) int {
	x := *e
	for i, b := range p {
		x.step(b)
		if x.Ground() {
			return i + 1
		}
	}
	return -1
}

// step advances over one byte. Feed's fast path relies on ESC being the
// only byte that starts a sequence in ground state, and on any byte that
// is not a UTF-8 continuation setting utf8 alone: if C1 controls ever
// start sequences here, Feed (and oscScanner.scan) must change with it.
func (e *escTracker) step(b byte) {
	// CAN and SUB end any sequence or string.
	if b == 0x18 || b == 0x1a {
		e.st, e.utf8 = stGround, 0
		return
	}
	switch e.st {
	case stGround:
		if e.utf8 > 0 {
			if b&0xc0 == 0x80 {
				e.utf8--
				return
			}
			e.utf8 = 0 // a broken character; b starts afresh
		}
		switch {
		case b == 0x1b:
			e.st = stEsc
		case b >= 0xc2 && b <= 0xdf:
			e.utf8 = 1
		case b >= 0xe0 && b <= 0xef:
			e.utf8 = 2
		case b >= 0xf0 && b <= 0xf4:
			e.utf8 = 3
		}
	case stEsc:
		switch {
		case b == 0x1b:
		case b < 0x20 || b == 0x7f: // executed or ignored inside the sequence
		case b <= 0x2f:
			e.st = stEscInter
		case b == '[':
			e.st = stCSI
		case b == ']':
			e.st = stOSC
		case b == 'P' || b == 'X' || b == '^' || b == '_':
			e.st = stString
		default:
			e.st = stGround
		}
	case stEscInter:
		switch {
		case b == 0x1b:
			e.st = stEsc
		case b < 0x20 || b == 0x7f || (b >= 0x20 && b <= 0x2f):
		default:
			e.st = stGround
		}
	case stCSI:
		switch {
		case b == 0x1b:
			e.st = stEsc
		case b >= 0x40 && b <= 0x7e:
			e.st = stGround
		}
	case stOSC:
		switch b {
		case 0x07:
			e.st = stGround
		case 0x1b:
			e.st = stOSCEsc
		}
	case stString:
		if b == 0x1b {
			e.st = stStringEsc
		}
	case stOSCEsc, stStringEsc:
		if b == '\\' {
			e.st = stGround
			return
		}
		// ESC that is not ST ends the string and starts a sequence.
		e.st = stEsc
		e.step(b)
	}
}
