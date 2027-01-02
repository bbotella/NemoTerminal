// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// wavHeader builds a PCM RIFF header. Callers cap the sample count so
// the 32-bit RIFF length includes the format and data chunk headers.
func wavHeader(rate, channels int, n uint32) []byte {
	p := make([]byte, 44)
	le := binary.LittleEndian
	copy(p, "RIFF")
	le.PutUint32(p[4:], 36+n)
	copy(p[8:], "WAVEfmt ")
	le.PutUint32(p[16:], 16)
	le.PutUint16(p[20:], 1)
	le.PutUint16(p[22:], uint16(channels))
	le.PutUint32(p[24:], uint32(rate))
	le.PutUint32(p[28:], uint32(rate*channels*2))
	le.PutUint16(p[32:], uint16(2*channels))
	le.PutUint16(p[34:], 16)
	copy(p[36:], "data")
	le.PutUint32(p[40:], n)
	return p
}

var errWAV = errors.New("not a WAV file")

func microphoneWAV(r io.Reader) (*io.LimitedReader, error) {
	le := binary.LittleEndian
	var hdr [16]byte
	if _, e := io.ReadFull(r, hdr[:12]); e != nil || string(hdr[:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, errWAV
	}
	remaining := int64(le.Uint32(hdr[4:])) - 4
	format := false
	// Skip metadata without allocating from file-supplied sizes.
	for i := 0; remaining >= 8 && i < 4096; i++ {
		if _, e := io.ReadFull(r, hdr[:8]); e != nil {
			return nil, errWAV
		}
		n := int64(le.Uint32(hdr[4:]))
		remaining -= 8
		if n > remaining {
			return nil, errWAV
		}
		skip := n + n%2
		remaining -= skip
		switch string(hdr[:4]) {
		case "fmt ":
			if n < 16 {
				return nil, errWAV
			}
			if _, e := io.ReadFull(r, hdr[:]); e != nil {
				return nil, errWAV
			}
			if le.Uint16(hdr[:]) != 1 || le.Uint16(hdr[2:]) != 1 || le.Uint32(hdr[4:]) != 16000 || le.Uint16(hdr[12:]) != 2 || le.Uint16(hdr[14:]) != 16 {
				return nil, fmt.Errorf("expected 16 kHz, 16-bit mono PCM")
			}
			format = true
			skip -= 16
		case "data":
			if !format || n%2 != 0 {
				return nil, errWAV
			}
			return &io.LimitedReader{R: r, N: n}, nil
		}
		if _, e := io.CopyN(io.Discard, r, skip); e != nil {
			return nil, errWAV
		}
	}
	return nil, errWAV
}
