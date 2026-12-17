// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"
)

// safe makes a server-supplied string harmless to print on a terminal:
// C0 and C1 control characters and DEL become \xNN escapes, so a label
// holding ESC sequences cannot set titles, move the cursor or write the
// clipboard of whoever lists it (CLI-OUT-001).
func safe(s string) string {
	if !strings.ContainsFunc(s, isControl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if isControl(r) {
			fmt.Fprintf(&b, `\x%02x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isControl(r rune) bool { return r < 0x20 || (r >= 0x7f && r <= 0x9f) }
