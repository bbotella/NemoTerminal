// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/vt"
)

// outputSample is terminal output as programs write it: base64 lines, or
// seq's short numbered lines, each with CR LF as a PTY gives them.
func outputSample(kind string) []byte {
	var b bytes.Buffer
	switch kind {
	case "base64":
		raw := make([]byte, 3<<20)
		rand.Read(raw)
		s := base64.StdEncoding.EncodeToString(raw)
		for len(s) > 76 {
			b.WriteString(s[:76])
			b.WriteString("\r\n")
			s = s[76:]
		}
	case "seq":
		for i := 1; b.Len() < 4<<20; i++ {
			fmt.Fprintf(&b, "%d\r\n", i)
		}
	}
	return b.Bytes()
}

// BenchmarkOutputPath measures, per step, what the read loop does with
// output, fed in reads of the size a PTY gives.
func BenchmarkOutputPath(b *testing.B) {
	for _, kind := range []string{"base64", "seq"} {
		data := outputSample(kind)
		for _, read := range []int{122, 1024} {
			feed := func(b *testing.B, f func([]byte)) {
				b.SetBytes(int64(len(data)))
				for i := 0; i < b.N; i++ {
					for p := data; len(p) > 0; {
						n := min(read, len(p))
						f(p[:n])
						p = p[n:]
					}
				}
			}
			name := fmt.Sprintf("%s/read%d", kind, read)
			b.Run(name+"/esc", func(b *testing.B) {
				var e escTracker
				feed(b, e.Feed)
			})
			b.Run(name+"/osc", func(b *testing.B) {
				var sc oscScanner
				feed(b, func(p []byte) { sc.scan(p, func(scanEvent) {}) })
			})
			for _, eng := range []string{"cvt", "libghostty-vt"} {
				if !vt.Available(eng) {
					continue
				}
				b.Run(name+"/vt-"+eng, func(b *testing.B) {
					t := vt.New(vt.Options{Cols: 80, Rows: 24, Engine: eng})
					defer t.Close()
					feed(b, func(p []byte) { t.Write(p) })
				})
			}
		}
	}
}
