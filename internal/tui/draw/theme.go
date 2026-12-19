// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package draw

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Theme is how the UI's own parts look. Colours are indexed so that they
// follow the outer terminal's palette; client.lua can change them
// (TUI-CFG-001).
type Theme struct {
	Border, FocusBorder                      uv.Style
	TabBar, Tab, TabActive, TabActivity      uv.Style
	TabBell                                  uv.Style
	Status                                   uv.Style
	Sidebar, SidebarCurrent, SidebarSelected uv.Style
	Mark, Message                            uv.Style
	Borders                                  Borders
}

// Borders are the characters borders and dividers are drawn with.
type Borders struct {
	H, V                    string // horizontal, vertical
	TopLeft, TopRight       string
	BottomLeft, BottomRight string
	Cross                   string // ┼
	TeeRight, TeeLeft       string // ├ ┤
	TeeDown, TeeUp          string // ┬ ┴
}

// BorderSets are the sets settings.border names.
var BorderSets = map[string]Borders{
	"rounded": {"─", "│", "╭", "╮", "╰", "╯", "┼", "├", "┤", "┬", "┴"},
	"single":  {"─", "│", "┌", "┐", "└", "┘", "┼", "├", "┤", "┬", "┴"},
	"double":  {"═", "║", "╔", "╗", "╚", "╝", "╬", "╠", "╣", "╦", "╩"},
	"heavy":   {"━", "┃", "┏", "┓", "┗", "┛", "╋", "┣", "┫", "┳", "┻"},
	"ascii":   {"-", "|", "+", "+", "+", "+", "+", "+", "+", "+", "+"},
}

// or gives the rounded set for a zero Borders.
func (b Borders) or() Borders {
	if b.H == "" {
		return BorderSets["rounded"]
	}
	return b
}

// DefaultTheme is the theme without configuration.
func DefaultTheme() Theme {
	return Theme{
		Border:          uv.Style{Fg: ansi.BrightBlack},
		FocusBorder:     uv.Style{Fg: ansi.Green},
		TabBar:          uv.Style{},
		Tab:             uv.Style{Fg: ansi.White},
		TabActive:       uv.Style{Fg: ansi.Black, Bg: ansi.Green, Attrs: uv.AttrBold},
		TabActivity:     uv.Style{Fg: ansi.Yellow},
		TabBell:         uv.Style{Fg: ansi.Red, Attrs: uv.AttrBold},
		Status:          uv.Style{Fg: ansi.White, Bg: ansi.BrightBlack},
		Sidebar:         uv.Style{},
		SidebarCurrent:  uv.Style{Fg: ansi.Green, Attrs: uv.AttrBold},
		SidebarSelected: uv.Style{Fg: ansi.Black, Bg: ansi.White},
		Mark:            uv.Style{Fg: ansi.Yellow},
		Message:         uv.Style{Attrs: uv.AttrBold},
		Borders:         BorderSets["rounded"],
	}
}
