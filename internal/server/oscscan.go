// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"

	"github.com/bbotella/NemoTerminal/internal/osc/status"
)

// oscScanner finds, in program output and in stream order, the sequences the
// server acts on itself: OSC 7501 (with its terminator, for query replies),
// OSC 133, OSC 7577, the window title (OSC 0 and 2), notifications and
// progress (OSC 9 and 777), the working directory (OSC 7 and OSC 1337
// CurrentDir), clipboard writes (OSC 52) and RIS (ESC c). The emulator still sees every byte; this only
// watches. It keeps state across reads, so a sequence split between two
// reads is still found.
//
// It frames OSC strings as the reference's emulator does (STATUS-WIRE-001,
// observed): C0 controls other than BEL, ESC, CAN and SUB are dropped from
// the body, and an ESC ends the string with the ST terminator whatever byte
// follows it; that byte then starts a new escape sequence.
type oscScanner struct {
	state   int
	body    []byte
	tooLong bool
}

const (
	scGround = iota
	scEsc
	scOSC
	scOSCEsc
	scStr // DCS, SOS, PM or APC: ignored until ST, as the emulator does
	scStrEsc
)

// maxScanBody bounds a watched OSC body. Longer OSC 7501 sequences are
// refused by the protocol anyway (OSC7501-LIMIT-001). Clipboard writes may
// be longer, up to maxClipBody (TERM-CLIP-001, nemo-choice).
const (
	maxScanBody = 2 * status.MaxSequence
	maxClipBody = 4 << 20
)

type scanEvent struct {
	kind int // evOSC or evRIS
	body []byte
	term status.Terminator
}

const (
	evOSC = iota
	evRIS
)

func (sc *oscScanner) scan(p []byte, emit func(scanEvent)) {
	for i := 0; i < len(p); i++ {
		if sc.state == scGround {
			// Only ESC leaves the ground state: skip to the next one.
			k := bytes.IndexByte(p[i:], 0x1b)
			if k < 0 {
				return
			}
			i += k
		}
		c := p[i]
		switch sc.state {
		case scGround:
			if c == 0x1b {
				sc.state = scEsc
			}
		case scEsc:
			switch c {
			case ']':
				sc.state, sc.body, sc.tooLong = scOSC, sc.body[:0], false
			case 'c':
				sc.state = scGround
				emit(scanEvent{kind: evRIS})
			case 'P', 'X', '^', '_':
				sc.state = scStr
			case 0x1b:
				// stay
			default:
				sc.state = scGround
			}
		case scOSC:
			switch c {
			case 0x07:
				sc.finish(status.TermBEL, emit)
			case 0x1b:
				sc.state = scOSCEsc
			case 0x18, 0x1a: // CAN, SUB abort the sequence
				sc.state = scGround
			default:
				if c < 0x20 {
					continue // other C0 controls never reach the body
				}
				if len(sc.body) < maxScanBody || (len(sc.body) < maxClipBody && bytes.HasPrefix(sc.body, []byte("52;"))) {
					sc.body = append(sc.body, c)
				} else {
					sc.tooLong = true
				}
			}
		case scStr:
			switch c {
			case 0x1b:
				sc.state = scStrEsc
			case 0x18, 0x1a:
				sc.state = scGround
			}
		case scStrEsc:
			switch c {
			case '\\':
				sc.state = scGround
			case 0x1b:
				// stay: tmux passthrough doubles ESC
			default:
				sc.state = scStr
			}
		case scOSCEsc:
			// ESC ends the OSC; ESC \ is ST proper, and any other byte
			// after ESC also dispatches it (as ST) and begins a new escape.
			sc.finish(status.TermST, emit)
			if c != '\\' {
				sc.state = scEsc
				sc.scan([]byte{c}, emit)
			}
		}
	}
}

func (sc *oscScanner) finish(term status.Terminator, emit func(scanEvent)) {
	sc.state = scGround
	if sc.tooLong {
		return
	}
	if bytes.HasPrefix(sc.body, []byte("7501;")) || bytes.HasPrefix(sc.body, []byte("133;")) || bytes.HasPrefix(sc.body, []byte("7577;")) ||
		bytes.HasPrefix(sc.body, []byte("0;")) || bytes.HasPrefix(sc.body, []byte("2;")) ||
		bytes.HasPrefix(sc.body, []byte("9;")) || bytes.HasPrefix(sc.body, []byte("777;")) ||
		bytes.HasPrefix(sc.body, []byte("7;")) || bytes.HasPrefix(sc.body, []byte("1337;CurrentDir=")) ||
		bytes.HasPrefix(sc.body, []byte("52;")) {
		emit(scanEvent{kind: evOSC, body: append([]byte(nil), sc.body...), term: term})
	}
}
