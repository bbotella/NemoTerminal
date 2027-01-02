// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"encoding/binary"
	"errors"
)

// Data stream constants (spec/protocols/data-stream.md).
const (
	DataTerminalRex  = "rex.data.terminal.v1"
	DataTerminalNemo = "nemo.data.terminal.v1"
	// DataBytes carries a tar stream each way for fs blocks (FS-DATA-001).
	DataBytes       = "rex.data.bytes.v1"
	DataRefTerminal = "terminal"
	DataRefAudio    = "audio"
	MicrophonePCM   = "rex.data.audio.microphone.pcm16k.v1"
	SpeakerPCM      = "rex.data.audio.speaker.pcm48k.stereo.v1"

	DataHello  byte = 0x01 // DATA-HS-001
	DataAccept byte = 0x81 // DATA-HS-002
	DataReject byte = 0x82 // DATA-HS-003

	RejectTicket      byte = 0x01
	RejectBusy        byte = 0x02 // the client already streams the block
	RejectMalformed   byte = 0x05
	RejectSubprotocol byte = 0x07

	// nemo.data.terminal.v1 frames (DATA-TERM-002).
	FrameSnapshot byte = 0x10
	FrameOutput   byte = 0x11
	FrameExit     byte = 0x12
	FrameInput    byte = 0x20
	FrameResize   byte = 0x21

	TicketBytes = 16
	// AcceptBytes is the size of ACCEPT: type, channel ID, three zero
	// bytes, lifetime, nonce (DATA-HS-002).
	AcceptBytes = 1 + 16 + 3 + 4 + 8
)

// Accept is the server's ACCEPT message (DATA-HS-002).
type Accept struct {
	// ChannelID is random per data connection.
	ChannelID [16]byte
	// Lifetime is the u32 that follows; the reference always sends 60000.
	Lifetime uint32
	// Nonce marks the stream's in-band control messages.
	Nonce uint64
}

// Marshal encodes an ACCEPT message.
func (a Accept) Marshal() []byte {
	b := make([]byte, AcceptBytes)
	b[0] = DataAccept
	copy(b[1:17], a.ChannelID[:])
	// b[17:20] stay zero.
	binary.LittleEndian.PutUint32(b[20:24], a.Lifetime)
	binary.LittleEndian.PutUint64(b[24:32], a.Nonce)
	return b
}

// ParseAccept decodes an ACCEPT message, or reports a REJECT's reason.
func ParseAccept(b []byte) (Accept, error) {
	var a Accept
	if len(b) == 2 && b[0] == DataReject {
		return a, &RejectError{Reason: b[1]}
	}
	if len(b) != AcceptBytes || b[0] != DataAccept {
		return a, errors.New("malformed data handshake reply")
	}
	copy(a.ChannelID[:], b[1:17])
	a.Lifetime = binary.LittleEndian.Uint32(b[20:24])
	a.Nonce = binary.LittleEndian.Uint64(b[24:32])
	return a, nil
}

// RejectError is a REJECT from the server.
type RejectError struct{ Reason byte }

func (e *RejectError) Error() string {
	switch e.Reason {
	case RejectTicket:
		return "data connection rejected: unknown or used ticket"
	case RejectBusy:
		return "data connection rejected: this client already streams the block"
	case RejectMalformed:
		return "data connection rejected: malformed hello"
	case RejectSubprotocol:
		return "data connection rejected: subprotocol not supported"
	}
	return "data connection rejected"
}

// SizeFrame encodes a SNAPSHOT header or a RESIZE frame body.
func SizeFrame(kind byte, cols, rows int, rest []byte) []byte {
	b := make([]byte, 5, 5+len(rest))
	b[0] = kind
	binary.LittleEndian.PutUint16(b[1:3], uint16(cols))
	binary.LittleEndian.PutUint16(b[3:5], uint16(rows))
	return append(b, rest...)
}

// ParseSize decodes the size at the start of a SNAPSHOT or RESIZE frame.
func ParseSize(b []byte) (cols, rows int, rest []byte, err error) {
	if len(b) < 5 {
		return 0, 0, nil, errors.New("short size frame")
	}
	return int(binary.LittleEndian.Uint16(b[1:3])), int(binary.LittleEndian.Uint16(b[3:5])), b[5:], nil
}

// Custom network helpers tunnel one ordinary byte stream per request.
const (
	NetworkPath  = "/api/net/dial"
	BytesUpgrade = "rex.bytes.v1"
)
