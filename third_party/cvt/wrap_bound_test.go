package cvt

// The nemo authors (2026): the cost of a reflow follows what it keeps.

import (
	"runtime"
	"strings"
	"testing"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
)

// fullScrollback returns a cols×rows emulator whose scrollback of maxLines
// lines is full of lines n characters long.
func fullScrollback(cols, rows, maxLines, n int) *Emulator {
	e := NewEmulator(cols, rows)
	e.SetScrollbackSize(maxLines)
	line := []byte(strings.Repeat("abcdefghij", n/10) + "\r\n")
	for range maxLines * (1 + n/cols) {
		_, _ = e.Write(line)
	}
	return e
}

// allocated returns the bytes f allocates.
func allocated(f func()) uint64 {
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// covers: TERM-RESIZE-004
func TestReflowAllocatesWhatItKeeps(t *testing.T) {
	const maxLines, rows = 20_000, 40
	e := fullScrollback(120, rows, maxLines, 200)
	defer e.Close()
	// What is kept: a full scrollback and the screen, rows of at most
	// width+2 cells, and a few slice headers for each row.
	kept := func(width int) uint64 {
		return uint64((maxLines + rows) * ((width+2)*int(unsafe.Sizeof(uv.Cell{})) + 128))
	}
	for _, width := range []int{20, 1, 120} {
		got := allocated(func() { e.Resize(width, rows) })
		if got > 2*kept(width) {
			t.Fatalf("reflowing to %d columns allocated %d bytes, want at most %d (twice what is kept)", width, got, 2*kept(width))
		}
		if n := e.Scrollback().Len(); width < 120 && n != maxLines {
			t.Fatalf("scrollback has %d lines, want %d", n, maxLines)
		}
	}
}

func BenchmarkReflowFullScrollback(b *testing.B) {
	e := fullScrollback(120, 40, 100_000, 200)
	defer e.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			e.Resize(20, 40)
		} else {
			e.Resize(120, 40)
		}
	}
}
