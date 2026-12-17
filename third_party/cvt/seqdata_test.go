package cvt

// nemo patch tests: the parser's payload buffer grows on demand (growData).

import (
	"bytes"
	"runtime"
	"testing"
)

// oscPayload sends OSC 9999 with a payload of n bytes and returns what the
// handler received.
func oscPayload(t *testing.T, e *Emulator, n int) []byte {
	t.Helper()
	var got []byte
	e.RegisterOscHandler(9999, func(data []byte) bool {
		got = append([]byte(nil), data...)
		return true
	})
	payload := bytes.Repeat([]byte("abcdefgh"), n/8+1)[:n]
	if _, err := e.Write(append(append([]byte("\x1b]9999;"), payload...), 0x07)); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSeqDataGrowsAndKeepsPayload(t *testing.T) {
	e := NewEmulator(80, 24)
	for _, n := range []int{10, minSeqData - 10, minSeqData + 10, 70000, 1 << 20} {
		got := oscPayload(t, e, n)
		prefix := len("9999;")
		if len(got) != prefix+n || !bytes.Equal(got[prefix:], bytes.Repeat([]byte("abcdefgh"), n/8+1)[:n]) {
			t.Fatalf("payload of %d bytes: handler got %d bytes", n, len(got)-prefix)
		}
	}
	// The next sequence gives the large buffer back.
	oscPayload(t, e, 10)
	if c := cap(e.parser.Data()); c > minSeqData {
		t.Errorf("buffer still %d bytes after a small sequence", c)
	}
}

func TestSeqDataCappedAsBefore(t *testing.T) {
	e := NewEmulator(80, 24)
	got := oscPayload(t, e, maxSeqData+100000)
	if len(got) != maxSeqData {
		t.Fatalf("handler got %d bytes, want the cap %d", len(got), maxSeqData)
	}
	// What follows the cut sequence is read normally.
	if _, err := e.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	if c := e.CellAt(0, 0); c == nil || c.Content != "o" {
		t.Errorf("text after the sequence: %+v", c)
	}
}

func TestNewEmulatorIsSmall(t *testing.T) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	es := make([]*Emulator, 20)
	for i := range es {
		es[i] = NewEmulator(80, 24)
	}
	runtime.ReadMemStats(&after)
	if per := (after.TotalAlloc - before.TotalAlloc) / uint64(len(es)); per > 1<<20 {
		t.Errorf("a new emulator allocates %d KiB", per>>10)
	}
	runtime.KeepAlive(es)
}
