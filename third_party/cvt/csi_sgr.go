package cvt

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// handleSgr handles Select Graphic Rendition (SGR) escape sequences.
func (e *Emulator) handleSgr(params ansi.Params) {
	pen := &e.scr.cur.Pen
	// SGR 21 is a double underline in ECMA-48 and xterm, which ReadStyle
	// doesn't know, so it is applied between the parts ReadStyle reads.
	start := 0
	for i := 0; i < len(params); i++ {
		switch v := params[i].Param(0); {
		case params[i].HasMore():
			// Sub-parameters, as in 4:3 or 38:2::r:g:b.
			for i < len(params) && params[i].HasMore() {
				i++
			}
		case v == 38 || v == 48 || v == 58:
			// 38;5;n and 38;2;r;g;b.
			if mode, _, _ := params.Param(i+1, 0); mode == 5 {
				i += 2
			} else if mode == 2 {
				i += 4
			}
		case v == 21:
			if i > start {
				uv.ReadStyle(params[start:i], pen)
			}
			pen.Underline = uv.UnderlineDouble
			start = i + 1
		}
	}
	if start == 0 || start < len(params) {
		uv.ReadStyle(params[start:], pen)
	}
}
