// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unicode"
)

// Unknown shell scripts called "nu" need not understand Nu expressions.
// Read only the interpreter marker, never the whole file or a stream.
func nativeNu(path string) bool {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return false
	}
	var first [2]byte
	_, err = io.ReadFull(f, first[:])
	return err == nil && string(first[:]) != "#!"
}

// Nu interprets bare words as typed values, globs or flags. Quote every
// element independently, without a leading interpolation marker. Quoting
// controls also keeps a resumed command on a single input line.
func nuWords(argv []string) string {
	var out strings.Builder
	for i, arg := range argv {
		if i > 0 {
			out.WriteByte(' ')
		}
		out.WriteByte('"')
		for _, r := range arg {
			switch {
			case r == '\\' || r == '"':
				out.WriteByte('\\')
				out.WriteRune(r)
			case unicode.IsControl(r):
				fmt.Fprintf(&out, `\u{%x}`, r)
			default:
				out.WriteRune(r)
			}
		}
		out.WriteByte('"')
	}
	return out.String()
}
