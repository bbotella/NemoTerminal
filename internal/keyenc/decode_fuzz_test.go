// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keyenc

import (
	"bytes"
	"testing"
)

// FuzzDecode feeds arbitrary input, pastes included, in arbitrary chunks:
// the decoder must not panic, and the tokens' raw bytes must give the
// input back exactly, so nothing typed is lost or invented.
//
// covers: ATTACH-KEYS-002
func FuzzDecode(f *testing.F) {
	for _, s := range []string{"abc", "\x1b[A", "\x1b[1;5C", "\x1b[200~paste\x1b[201~", "\x1b[97;5u",
		"\x1b[<0;10;5M", "\x1b]11;rgb:0/0/0\x1b\\", "\x1bOP", "é€😀", "\x1b", "\x1b[", "\x7f\x00\x1d"} {
		f.Add([]byte(s), uint8(3))
	}
	f.Fuzz(func(t *testing.T, in []byte, chunk uint8) {
		n := int(chunk%16) + 1
		var d Decoder
		var got []byte
		for i := 0; i < len(in); i += n {
			end := min(i+n, len(in))
			for _, tok := range d.Feed(in[i:end]) {
				got = append(got, tok.Raw...)
			}
		}
		for _, tok := range d.Flush() {
			got = append(got, tok.Raw...)
		}
		if !bytes.Equal(got, in) {
			t.Fatalf("raw bytes differ:\n in  %q\n got %q", in, got)
		}
	})
}
