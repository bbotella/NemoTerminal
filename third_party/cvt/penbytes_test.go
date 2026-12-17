package cvt

// nemo patch tests: the scrollback's byte limit counts the styles and
// links its lines share, each once (TERM-VT-001).

import (
	"fmt"
	"strings"
	"testing"
)

func linkLine(url string) string {
	return "\x1b]8;;" + url + "\x1b\\link\x1b]8;;\x1b\\\r\n"
}

func TestScrollbackCountsLinkText(t *testing.T) {
	e := NewEmulator(80, 4)
	sb := e.Scrollback()
	sb.SetMaxBytes(1 << 20)
	// 400 lines, each with its own 10 KiB URL: 4 MiB of link text, so the
	// 1 MiB limit must drop lines.
	for i := 0; i < 400; i++ {
		url := fmt.Sprintf("https://x/%d/%s", i, strings.Repeat("u", 10<<10))
		if _, err := e.Write([]byte(linkLine(url))); err != nil {
			t.Fatal(err)
		}
	}
	if sb.Bytes() > 1<<20 {
		t.Errorf("scrollback counts %d bytes, over the 1 MiB limit", sb.Bytes())
	}
	if sb.Len() >= 300 {
		t.Errorf("kept %d lines: the link text is not counted", sb.Len())
	}
	if err := e.CheckState(); err != nil {
		t.Fatal(err)
	}
}

func TestScrollbackCountsSharedLinkOnce(t *testing.T) {
	e := NewEmulator(80, 4)
	sb := e.Scrollback()
	url := "https://x/" + strings.Repeat("u", 10<<10)
	for i := 0; i < 200; i++ {
		if _, err := e.Write([]byte(linkLine(url))); err != nil {
			t.Fatal(err)
		}
	}
	// One pen holds the URL for every line: counted once, not 200 times.
	if sb.Bytes() > 100<<10 {
		t.Errorf("scrollback counts %d bytes for one shared 10 KiB link", sb.Bytes())
	}
	if err := e.CheckState(); err != nil {
		t.Fatal(err)
	}
	sb.Clear()
	if sb.Bytes() != 0 {
		t.Errorf("after Clear: %d bytes", sb.Bytes())
	}
}
