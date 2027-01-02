// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	lua "github.com/yuin/gopher-lua"
)

// covers: LUA-STYLE-001
func TestStyleSpan(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	f := newFrame(12, 5)
	L.SetGlobal("frame", f.value(L))
	L.SetGlobal("tui", tuiTable(L))
	if err := L.DoString(`
 local a=tui.style{fg="bright_blue",bg="#fe0",bold=true}
 local b=tui.style{fg=1,underline=true}
 assert(type(a)=="userdata" and tostring(a)=="rex.tui.style")
 assert(tostring(b("hello"))=="hello")
 frame:print(1,1,"p",a("界"),b(25)," world")
 frame:print(4,1,"X")
 frame:row(2):fill(a)
 frame:print(1,3,"x\27]8;;url\7")
 frame:print(10,4,"z",b("界!"))
 frame:print(1,5,a("hi"),"-",b("ok"))
 assert(not pcall(tui.style,{fg=256}))
 assert(not pcall(tui.style,{fg="bad"}))
 assert(not pcall(tui.style,{italic=2}))
 assert(not pcall(function()frame:print(1,1,{})end))
 `); err != nil {
		t.Fatal(err)
	}
	if got := ansi.Strip(f.lines[0]); got != "p界X5 world" {
		t.Errorf("overlap %q", got)
	}
	if !strings.Contains(f.lines[1], "48;2;255;238;0") || ansi.StringWidth(f.lines[1]) != 12 {
		t.Errorf("fill %q", f.lines[1])
	}
	if strings.ContainsAny(f.lines[2], "\x1b\x07") {
		t.Fatal("unescaped input")
	}
	if got := ansi.Strip(f.lines[3]); got != "         z界" {
		t.Errorf("clip %q", got)
	}
	if got := f.lines[4]; ansi.Strip(got) != "hi-ok" || !strings.Contains(got, "38;5;12") || !strings.Contains(got, "38;5;1m") {
		t.Errorf("spans %q", got)
	}
}
