// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// wsDecoder turns one direction of a connection into log records. Bytes up to
// the end of the HTTP upgrade headers are reported raw; after that the stream
// is parsed as WebSocket frames (RFC 6455), unmasked, and inflated when the
// RSV1 bit marks a permessage-deflate message.
type wsDecoder struct {
	buf       []byte
	upgraded  bool
	fragments []byte
	fragOp    byte
	fragZip   bool
}

type wsMsg struct {
	kind string
	data []byte
}

func (d *wsDecoder) feed(b []byte) []wsMsg {
	d.buf = append(d.buf, b...)
	var out []wsMsg
	if !d.upgraded {
		i := bytes.Index(d.buf, []byte("\r\n\r\n"))
		if i < 0 {
			return nil
		}
		out = append(out, wsMsg{"http", append([]byte(nil), d.buf[:i+4]...)})
		d.buf = d.buf[i+4:]
		d.upgraded = true
	}
	for {
		m, n, ok := d.frame()
		if !ok {
			return out
		}
		d.buf = d.buf[n:]
		if m != nil {
			out = append(out, *m)
		}
	}
}

// frame parses one complete frame from d.buf. It returns ok=false when more
// bytes are needed.
func (d *wsDecoder) frame() (*wsMsg, int, bool) {
	b := d.buf
	if len(b) < 2 {
		return nil, 0, false
	}
	fin := b[0]&0x80 != 0
	rsv1 := b[0]&0x40 != 0
	op := b[0] & 0x0f
	masked := b[1]&0x80 != 0
	n := uint64(b[1] & 0x7f)
	h := 2
	switch n {
	case 126:
		if len(b) < 4 {
			return nil, 0, false
		}
		n = uint64(binary.BigEndian.Uint16(b[2:4]))
		h = 4
	case 127:
		if len(b) < 10 {
			return nil, 0, false
		}
		n = binary.BigEndian.Uint64(b[2:10])
		h = 10
	}
	var key []byte
	if masked {
		if len(b) < h+4 {
			return nil, 0, false
		}
		key = b[h : h+4]
		h += 4
	}
	if uint64(len(b)-h) < n {
		return nil, 0, false
	}
	payload := append([]byte(nil), b[h:h+int(n)]...)
	for i := range payload {
		if masked {
			payload[i] ^= key[i%4]
		}
	}
	total := h + int(n)
	if op >= 0x8 { // control frame
		return &wsMsg{fmt.Sprintf("ws-ctl op=%d", op), payload}, total, true
	}
	if op != 0 {
		d.fragOp, d.fragZip, d.fragments = op, rsv1, nil
	}
	d.fragments = append(d.fragments, payload...)
	if !fin {
		return nil, total, true
	}
	data := d.fragments
	kind := map[byte]string{1: "ws-text", 2: "ws-binary"}[d.fragOp]
	if d.fragZip {
		data, kind = inflate(data, kind)
	}
	return &wsMsg{kind, data}, total, true
}

// inflate decompresses one permessage-deflate message (RFC 7692 §7.2.2).
// The appended empty block ends the data without ending the stream, so the
// reader stops with io.ErrUnexpectedEOF: that is the normal outcome. Any
// other error (for example a back-reference into an earlier message, if
// context takeover were negotiated) is named in the kind, together with
// whatever was inflated before it, so a partial message is never shown as
// complete. If nothing could be inflated, the raw payload is kept.
func inflate(data []byte, kind string) ([]byte, string) {
	r := flate.NewReader(io.MultiReader(bytes.NewReader(data), bytes.NewReader([]byte{0, 0, 0xff, 0xff})))
	z, err := io.ReadAll(r)
	switch {
	case err == nil || errors.Is(err, io.ErrUnexpectedEOF):
		return z, kind + " deflated"
	case len(z) > 0:
		return z, fmt.Sprintf("%s deflated-truncated err=%q", kind, err.Error())
	default:
		return data, fmt.Sprintf("%s deflate-failed err=%q (raw payload)", kind, err.Error())
	}
}
