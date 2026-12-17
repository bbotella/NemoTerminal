package cvt

// The nemo authors (2026): what the scrollback costs per kept line, how fast
// lines are pushed into it, and what a reflow of a full scrollback takes.

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// memLines returns n lines of output of the given kind, each 76 columns
// wide: plain base64-like text, text with an SGR before every word, or
// wide (CJK) characters.
func memLines(kind string, n int) []byte {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var b strings.Builder
	seed := uint32(7)
	next := func() uint32 {
		seed = seed*1664525 + 1013904223
		return seed >> 8
	}
	for i := 0; i < n; i++ {
		switch kind {
		case "plain":
			for range 76 {
				b.WriteByte(alphabet[next()%64])
			}
		case "color":
			col := 0
			for col < 70 {
				fmt.Fprintf(&b, "\x1b[%dm", 31+next()%7)
				w := 3 + int(next()%5)
				for range w {
					b.WriteByte(alphabet[next()%52])
				}
				b.WriteString("\x1b[0m ")
				col += w + 1
			}
		case "wide":
			for range 38 {
				b.WriteRune(rune(0x4e00 + next()%2000))
			}
		}
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

func heapInUse() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// peakHeap runs f and returns the most heap in use while it ran, above what
// was in use before.
func peakHeap(f func()) uint64 {
	base := heapInUse()
	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	f()
	close(stop)
	<-done
	if p := peak.Load(); p > base {
		return p - base
	}
	return 0
}

// BenchmarkScrollbackMemory fills a 100,000-line scrollback and reports the
// heap each kept line costs, then writes as many lines again, each
// replacing the oldest, and reports the time each takes (parsing included).
func BenchmarkScrollbackMemory(b *testing.B) {
	const lines = 100_000
	for _, kind := range []string{"plain", "color", "wide"} {
		data := memLines(kind, lines+24)
		write := func(e *Emulator) {
			for off := 0; off < len(data); off += 32 << 10 {
				_, _ = e.Write(data[off:min(off+32<<10, len(data))])
			}
		}
		b.Run(kind, func(b *testing.B) {
			b.StopTimer()
			e := NewEmulator(80, 24)
			defer e.Close()
			e.SetScrollbackSize(lines)
			before := heapInUse()
			write(e)
			perLine := float64(heapInUse()-before) / float64(e.Scrollback().Len())
			var el time.Duration
			b.StartTimer()
			for b.Loop() {
				start := time.Now()
				write(e)
				el += time.Since(start)
			}
			b.ReportMetric(float64(el.Nanoseconds())/float64(b.N*(lines+24)), "ns/line")
			b.ReportMetric(perLine, "B/line")
		})
	}
}

// BenchmarkReflowPeak reflows a full 100,000-line scrollback of 200-column
// lines between 120 and 20 columns and reports the peak heap a resize
// takes above the emulator's own.
func BenchmarkReflowPeak(b *testing.B) {
	e := fullScrollback(120, 40, 100_000, 200)
	defer e.Close()
	b.ResetTimer()
	var peak uint64
	for i := 0; b.Loop(); i++ {
		w := 20
		if i%2 == 1 {
			w = 120
		}
		b.StopTimer()
		p := peakHeap(func() {
			b.StartTimer()
			e.Resize(w, 40)
			b.StopTimer()
		})
		peak = max(peak, p)
		b.StartTimer()
	}
	b.ReportMetric(float64(peak)/(1<<20), "peakMiB")
}
