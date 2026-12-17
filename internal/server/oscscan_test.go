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
		"\x1b]7501;x\x1b[2J\x1b]7501;" + strings.Repeat("y", maxScanBody+1) + "\x07\x1b]7501;?\x1b\\" +
		"\x1bPtmux;\x1b\x1b]7501;state=hidden\x07\x1b\\\x1b_apc\x1b]7501;no\x07\x1b\\"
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
	want := "[7501;state=idle/BEL 133;A/ST 0;title/BEL RIS 7501;?/ST]" // titles are watched too (TERM-TITLE-001)
	if fmt.Sprint(got) != want {
		t.Fatalf("got %v\nwant %s", got, want)
	}
}

// covers: STATUS-WIRE-001
func FuzzOSCScanner(f *testing.F) {
	f.Add([]byte("a\x1b]7501;state=idle\x07b\x1bc\x1b]133;A\x1b\\"), uint8(3))
	f.Add([]byte("\x1bPtmux;\x1b\x1b]7501;x\x07\x1b\\\x1b]7577;pid=1\x1b\\"), uint8(7))
	f.Fuzz(func(t *testing.T, in []byte, step uint8) {
		collect := func(split int) []string {
			var sc oscScanner
			var got []string
			emit := func(ev scanEvent) {
				if len(ev.body) > maxScanBody {
					t.Fatalf("body of %d bytes", len(ev.body))
				}
				got = append(got, fmt.Sprintf("%d/%q/%d", ev.kind, ev.body, ev.term))
			}
			if split <= 0 {
				sc.scan(in, emit)
				return got
			}
			for i := 0; i < len(in); i += split {
				sc.scan(in[i:min(i+split, len(in))], emit)
			}
			return got
		}
		whole := fmt.Sprint(collect(0))
		if split := fmt.Sprint(collect(int(step%16) + 1)); split != whole {
			t.Fatalf("split reads differ:\n%s\n%s", whole, split)
		}
	})
}
