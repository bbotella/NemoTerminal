// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/osc/status"
)

// covers: STATUS-WIRE-001
func TestOSCScanner(t *testing.T) {
	in := "a\x1b]7501;state=idle\x07b\x1b]133;A\x1b\\\x1b]0;title\x07\x1bc" +
		"\x1b]7501;x\x1b[2J\x1b]7501;" + strings.Repeat("y", maxScanBody+1) + "\x07\x1b]7501;?\x1b\\"
	var sc oscScanner
	var got []string
	emit := func(ev scanEvent) {
		if ev.kind == evRIS {
			got = append(got, "RIS")
			return
		}
		term := "ST"
		if ev.term == status.TermBEL {
			term = "BEL"
		}
		got = append(got, fmt.Sprintf("%s/%s", ev.body, term))
	}
	// Byte by byte: sequences split across reads are still found.
	for i := 0; i < len(in); i++ {
		sc.scan([]byte{in[i]}, emit)
	}
	want := "[7501;state=idle/BEL 133;A/ST RIS 7501;?/ST]"
	if fmt.Sprint(got) != want {
		t.Fatalf("got %v\nwant %s", got, want)
	}
}
