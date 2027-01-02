// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"math"
	"strings"
	"time"
)

// A collection is a directory or a read-only archive index. Archive
// names are labels, never paths to read from or write to the filesystem.
type collection struct {
	entries []Item
	member  func(int) ([]byte, bool, error)
}

func archiveItem(name string, size int64, mode fs.FileMode, mod time.Time) Item {
	v := Item{Name: name, Kind: "file", Size: &size, Mode: mode.String()[1:], MIME: fileMIME(name)}
	if !mod.IsZero() {
		v.Modified = mod.Format(time.RFC3339Nano)
	}
	switch {
	case mode.IsDir():
		v.Kind = "directory"
		v.Size = nil
		v.MIME = "inode/directory"
	case !mode.IsRegular():
		v.Kind = "other"
		v.Size = nil
	}
	return v
}

func readMember(r io.Reader) ([]byte, bool, error) {
	b, e := io.ReadAll(io.LimitReader(r, maxFileBytes+1))
	if e != nil {
		return nil, false, e
	}
	return b[:min(maxFileBytes, len(b))], len(b) > maxFileBytes, nil
}

func archiveIndex(data []byte) (*collection, error) {
	if bytes.HasPrefix(data, []byte("PK")) {
		z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if e != nil {
			return nil, e
		}
		if len(z.File) > maxEntries {
			return nil, fmt.Errorf("too many archive entries")
		}
		c := &collection{entries: make([]Item, 0, len(z.File))}
		for _, f := range z.File {
			n := min(f.UncompressedSize64, uint64(math.MaxInt64))
			c.entries = append(c.entries, archiveItem(f.Name, int64(n), f.Mode(), f.Modified))
		}
		c.member = func(i int) ([]byte, bool, error) {
			r, err := z.File[i].Open()
			if err != nil {
				return nil, false, err
			}
			defer r.Close()
			return readMember(r)
		}
		return c, nil
	}
	// A compressed tar need not fit in memory when inflated. Scan a
	// bounded prefix, then read only the chosen member on selection.
	c := new(collection)
	var total int
	_, _, err := scanTar(data, -1, func(h *tar.Header) error {
		total += len(h.Name)
		if len(c.entries) >= maxEntries || total > maxFileBytes {
			return fmt.Errorf("archive index too large")
		}
		name := h.Name
		if h.FileInfo().IsDir() && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		c.entries = append(c.entries, archiveItem(name, h.Size, h.FileInfo().Mode(), h.ModTime))
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.member = func(index int) ([]byte, bool, error) { return scanTar(data, index, nil) }
	return c, nil
}

func scanTar(data []byte, index int, visit func(*tar.Header) error) ([]byte, bool, error) {
	var source io.Reader = bytes.NewReader(data)
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(source)
		if err != nil {
			return nil, false, err
		}
		defer z.Close()
		source = z
	}
	bounded := &io.LimitedReader{R: source, N: 32 << 20}
	r := tar.NewReader(bounded)
	for i := 0; ; i++ {
		h, e := r.Next()
		if e == io.EOF && index < 0 && bounded.N > 0 {
			return nil, false, nil
		}
		if e != nil {
			return nil, false, e
		}
		if i == index {
			return readMember(r)
		}
		if visit != nil {
			if err := visit(h); err != nil {
				return nil, false, err
			}
		}
	}
}
