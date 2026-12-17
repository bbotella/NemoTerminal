// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"testing"
	"time"
)

// covers: CLI-OUT-001
func TestSafeText(t *testing.T) {
	if got := safe("ok é\x1b]52;c;aGk=\x07\u009b\t"); got != `ok é\x1b]52;c;aGk=\x07\x9b\x09` {
		t.Errorf("safe = %q", got)
	}
	ev := `{"type":"session_event","payload":{"session_id":"session:x-aaaaaa","event":{"type":"session_label_changed","payload":{"label":"a\u001b[2Jb"}}}}`
	if line := eventText([]byte(ev), time.Now()); bytes.ContainsAny([]byte(line), "\x1b") {
		t.Errorf("events line keeps ESC: %q", line)
	}
	var b bytes.Buffer
	table(&b, "LABEL", [][]string{{"x\x1b[31m"}})
	if bytes.ContainsAny(b.Bytes(), "\x1b") {
		t.Errorf("table keeps ESC: %q", b.String())
	}
	b.Reset()
	view := []byte(`{"session_id":"s","label":"l\u001b]0;t\u0007","windows":[{"window_id":"w","label":"\u001bc"}]}`)
	_ = printInspect(&b, view, []byte(`{"clients":[{"principal":{"display":"\u001b[H"}}]}`), false, time.Now())
	if bytes.ContainsAny(b.Bytes(), "\x1b\x07") {
		t.Errorf("inspect keeps control characters: %q", b.String())
	}
}
