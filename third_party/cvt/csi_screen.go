package cvt

// Modified by the nemo authors (2026): see the patch notes in wrap.go.

import (
	uv "github.com/charmbracelet/ultraviolet"
)

// eraseCharacter erases n characters starting from the cursor position. It
// does not move the cursor. This is equivalent to [ansi.ECH].
func (e *Emulator) eraseCharacter(n int) {
	if n <= 0 {
		n = 1
	}
	x, y := e.scr.CursorPosition()
	rect := uv.Rect(x, y, n, 1)
	e.scr.FillArea(e.scr.blankCell(), rect)
	// An erased line no longer continues onto the next one.
	e.scr.setWrap(y, NoWrap)
	e.atPhantom = false
	// ECH does not move the cursor.
}
