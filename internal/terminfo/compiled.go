// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MarkerCap is the extended string capability that marks a compiled entry
// as nemo's own build; its value is the entry's revision (TI-ENTRY-003).
// Comparing compiled bytes cannot tell nemo's build apart, because every
// tic version lays the file out differently.
const MarkerCap = "Nemo"

// Revision is the value of MarkerCap in xterm-rex.ti. A test checks that
// the two agree.
const Revision = "1"

// Owner says who wrote a compiled entry file.
type Owner int

const (
	OwnerNone  Owner = iota // no such file
	OwnerNemo               // the file carries MarkerCap
	OwnerOther              // anything else: another program's entry, or not an entry at all
)

func (o Owner) String() string {
	switch o {
	case OwnerNemo:
		return "nemo"
	case OwnerOther:
		return "other"
	}
	return ""
}

// fileOwner reads a compiled entry (through symbolic links) and reports
// whether it is nemo's.
func fileOwner(p string) Owner {
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return OwnerNone
	}
	if err != nil || !st.Mode().IsRegular() {
		return OwnerOther
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return OwnerOther
	}
	if ext, err := extStrings(b); err == nil {
		if _, ok := ext[MarkerCap]; ok {
			return OwnerNemo
		}
	}
	return OwnerOther
}

// dirOwner is the owner of name inside one terminfo directory: OwnerNemo
// only when every layout's file that exists is nemo's, since the letter or
// the hex file is read depending on the platform's ncurses.
func dirOwner(dir, name string) Owner {
	own := OwnerNone
	for _, p := range entryPaths(dir, name) {
		switch fileOwner(p) {
		case OwnerOther:
			return OwnerOther
		case OwnerNemo:
			own = OwnerNemo
		}
	}
	return own
}

// entryDir is the terminfo directory holding a compiled entry file found
// by FindEntry (DIR/x/NAME).
func entryDir(p string) string { return filepath.Dir(filepath.Dir(p)) }

// entryNames lists the names of nemo's entry, as written on its first line.
func entryNames() []string {
	for _, l := range strings.Split(source, "\n") {
		if l == "" || strings.HasPrefix(l, "#") || l[0] == ' ' || l[0] == '\t' {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(l, ","), "|")
		if len(parts) > 1 {
			parts = parts[:len(parts)-1] // the last part is the description
		}
		return parts
	}
	return []string{Name}
}

var errCompiled = errors.New("not a compiled terminfo entry")

// compiledNames returns the names in a compiled entry's header, the
// description (the last part) left out.
func compiledNames(b []byte) []string {
	if len(b) < 12 {
		return nil
	}
	if m := binary.LittleEndian.Uint16(b); m != 0o432 && m != 0o1036 {
		return nil
	}
	n := int(int16(binary.LittleEndian.Uint16(b[2:])))
	if n <= 0 || 12+n > len(b) {
		return nil
	}
	parts := strings.Split(strings.TrimRight(string(b[12:12+n]), "\x00"), "|")
	if len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// extStrings returns the extended string capabilities of a compiled
// terminfo entry, in the format of term(5): the legacy one (magic 0432)
// or the one with 32-bit numbers (magic 01036).
func extStrings(b []byte) (map[string]string, error) {
	le := binary.LittleEndian
	short := func(off int) (int, bool) {
		if off+2 > len(b) {
			return 0, false
		}
		v := int(int16(le.Uint16(b[off:])))
		return v, true
	}
	if len(b) < 12 {
		return nil, errCompiled
	}
	numSize := 2
	switch le.Uint16(b) {
	case 0o432:
	case 0o1036:
		numSize = 4
	default:
		return nil, errCompiled
	}
	var h [5]int
	for i := range h {
		h[i], _ = short(2 + 2*i)
		if h[i] < 0 {
			return nil, errCompiled
		}
	}
	nameSize, nBool, nNum, nStr, strSize := h[0], h[1], h[2], h[3], h[4]
	off := 12 + nameSize + nBool
	off += off & 1
	off += nNum*numSize + nStr*2 + strSize
	off += off & 1
	if off+10 > len(b) {
		return map[string]string{}, nil // no extended capabilities
	}
	var x [5]int
	for i := range x {
		x[i], _ = short(off + 2*i)
		if x[i] < 0 {
			return nil, errCompiled
		}
	}
	xBool, xNum, xStr, tableSize := x[0], x[1], x[2], x[4]
	off += 10 + xBool
	off += off & 1
	off += xNum * numSize
	nNames := xBool + xNum + xStr
	offsets := make([]int, xStr+nNames)
	for i := range offsets {
		v, ok := short(off + 2*i)
		if !ok {
			return nil, errCompiled
		}
		offsets[i] = v
	}
	off += 2 * len(offsets)
	if off+tableSize > len(b) {
		return nil, errCompiled
	}
	table := b[off : off+tableSize]
	cstr := func(at int) (string, int, bool) {
		if at < 0 || at >= len(table) {
			return "", 0, false
		}
		end := at
		for end < len(table) && table[end] != 0 {
			end++
		}
		return string(table[at:end]), end + 1, true
	}
	// The values come first; the names start after the last of them.
	base := 0
	values := make([]string, xStr)
	present := make([]bool, xStr)
	for i := 0; i < xStr; i++ {
		if offsets[i] < 0 {
			continue
		}
		s, end, ok := cstr(offsets[i])
		if !ok {
			return nil, errCompiled
		}
		values[i], present[i] = s, true
		if end > base {
			base = end
		}
	}
	out := map[string]string{}
	for i := 0; i < xStr; i++ {
		if !present[i] {
			continue
		}
		name, _, ok := cstr(base + offsets[xStr+xBool+xNum+i])
		if !ok {
			return nil, errCompiled
		}
		out[name] = values[i]
	}
	return out, nil
}
