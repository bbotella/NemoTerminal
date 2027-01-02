// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"encoding/json"
	"fmt"
)

// Area is an optional pair of inclusive cell positions. Positions refer to
// one snapshot, so output arriving during a capture cannot move either end.
type Area struct {
	From      json.RawMessage `json:"from"`
	To        json.RawMessage `json:"to"`
	Rectangle bool            `json:"rectangle"`
}

type cellPos struct{ x, y int }

type cellRange struct {
	start, end cellPos
	rectangle  bool
}

func (a *Area) resolve(width, height, history, cx, cy int) (*cellRange, error) {
	if a == nil {
		return nil, nil
	}
	position := func(name string, raw json.RawMessage, def cellPos) (cellPos, error) {
		if len(raw) == 0 || string(raw) == "null" {
			return def, nil
		}
		if width < 1 || height < 1 {
			return cellPos{}, fmt.Errorf("%s: empty terminal", name)
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if s == "cursor" {
				return cellPos{min(width-1, cx), history + cy}, nil
			}
			return cellPos{}, fmt.Errorf("%s: unknown position %q", name, s)
		}
		var p struct {
			Tag string
			X   uint16
			Y   uint32
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return cellPos{}, fmt.Errorf("%s: %w", name, err)
		}
		x, y := int(p.X), int(p.Y)
		n, dy := height+history, 0
		switch p.Tag {
		case "active":
			n, dy = height, history
		case "history":
			n = history
		case "screen":
		default:
			return cellPos{}, fmt.Errorf("%s: expected active, history or screen, got %q", name, p.Tag)
		}
		if x >= width || y < 0 || y >= n {
			return cellPos{}, fmt.Errorf("%s: position %s %d,%d is outside the terminal", name, p.Tag, x, y)
		}
		return cellPos{x, y + dy}, nil
	}
	f, err := position("from", a.From, cellPos{})
	if err != nil {
		return nil, err
	}
	t, err := position("to", a.To, cellPos{width - 1, height + history - 1})
	if err != nil {
		return nil, err
	}
	if f.y > t.y || f.y == t.y && f.x > t.x {
		f, t = t, f
	}
	if a.Rectangle && f.x > t.x {
		f.x, t.x = t.x, f.x
	}
	return &cellRange{f, t, a.Rectangle}, nil
}

// sliceRange returns the clipped columns of an absolute row. Scrollback
// rows can have different lengths after a resize.
func (r *cellRange) sliceRange(y, n int) (int, int) {
	lo, hi := 0, n
	if r != nil {
		if y == r.start.y || r.rectangle {
			lo = min(r.start.x, n)
		}
		if y == r.end.y || r.rectangle {
			hi = min(r.end.x+1, n)
		}
	}
	return lo, hi
}
