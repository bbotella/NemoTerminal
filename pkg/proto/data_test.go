// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// An ACCEPT captured from the reference (Rex 1.0.1): 32 bytes, with three
// zero bytes between the channel ID and the u32 60000.
//
// covers: DATA-HS-002
func TestAcceptLayout(t *testing.T) {
	ref, _ := hex.DecodeString("81" + "3a966e668c80043afc26966d9b46b7e3" + "000000" + "60ea0000" + "1652654758edcede")
	a, err := ParseAccept(ref)
	if err != nil {
		t.Fatal(err)
	}
	if a.Lifetime != 60000 || a.Nonce != 0xdeceed5847655216 {
		t.Errorf("parsed %+v", a)
	}
	if hex.EncodeToString(a.ChannelID[:]) != "3a966e668c80043afc26966d9b46b7e3" {
		t.Errorf("channel ID %x", a.ChannelID)
	}
	if got := a.Marshal(); !bytes.Equal(got, ref) {
		t.Errorf("Marshal = %x, want %x", got, ref)
	}
	if _, err := ParseAccept(ref[:29]); err == nil {
		t.Error("29-byte ACCEPT accepted")
	}
	var rej *RejectError
	if _, err := ParseAccept([]byte{DataReject, RejectSubprotocol}); !errors.As(err, &rej) || rej.Reason != RejectSubprotocol {
		t.Errorf("reject = %v", err)
	}
}
