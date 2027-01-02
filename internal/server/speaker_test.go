// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"io"
	"testing"
)

// covers: MEDIA-SILENT-001
func TestSpeakerBuffers(t *testing.T) {
	silent := make([]byte, 3840)
	short := bytes.Repeat([]byte{1, 0, 0, 0}, 240)
	mixed := append(append(bytes.Clone(short), silent[:960]...), short...)
	r := io.MultiReader(bytes.NewReader(silent), bytes.NewReader(short), bytes.NewReader(silent), bytes.NewReader(mixed), bytes.NewReader(short[:1]), bytes.NewReader(short[1:]))
	var packets [][]byte
	err := relaySpeaker(r, func(p []byte) error {
		if len(p)%4 != 0 {
			t.Fatal("split stereo sample")
		}
		packets = append(packets, bytes.Clone(p))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 3 || !bytes.Equal(packets[0], short) || !bytes.Equal(packets[1], mixed) || !bytes.Equal(packets[2], short) {
		t.Fatal("incorrect speaker data")
	}
}
