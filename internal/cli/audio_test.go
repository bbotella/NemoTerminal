// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"io"
	"testing"
)

// covers: MEDIA-BLOCK-001
func TestPCMInput(t *testing.T) {
	pcm := []byte{0, 0, 1, 0, 0, 0}
	p := append(wavHeader(16000, 1, uint32(len(pcm))), pcm...)
	r, e := microphoneWAV(bytes.NewReader(p))
	if e != nil {
		t.Fatal(e)
	}
	if got, e := io.ReadAll(r); e != nil || !bytes.Equal(got, pcm) {
		t.Fatalf("read samples %v %v", got, e)
	}
	for _, v := range [][]byte{nil, p[:8], p[:17], wavHeader(48000, 2, 4), wavHeader(16000, 1, 3)} {
		if _, e := microphoneWAV(bytes.NewReader(v)); e == nil {
			t.Fatal("accepted invalid audio")
		}
	}
}
