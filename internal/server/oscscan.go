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
// progress (OSC 9 and 777) and RIS (ESC c). The emulator still sees every byte; this only
// watches. It keeps state across reads, so a sequence split between two
// reads is still found.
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
// refused by the protocol anyway (OSC7501-LIMIT-001).
const maxScanBody = 2 * status.MaxSequence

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
	for _, c := range p {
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
				if len(sc.body) < maxScanBody {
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
			if c == '\\' {
				sc.finish(status.TermST, emit)
			} else {
				// ESC inside an OSC aborts it and starts a new escape.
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
		bytes.HasPrefix(sc.body, []byte("9;")) || bytes.HasPrefix(sc.body, []byte("777;")) {
		emit(scanEvent{kind: evOSC, body: append([]byte(nil), sc.body...), term: term})
	}
}
