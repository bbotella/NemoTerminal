// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package xfer moves trees of files as tar streams over rex.data.bytes.v1
// (spec/features/020-files): what the server's fs blocks and nemo cp share.
package xfer

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Chunk is the most a frame carries.
const Chunk = 32 << 10

// MsgConn is a WebSocket connection.
type MsgConn interface {
	Reader(ctx context.Context) (websocket.MessageType, io.Reader, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
}

// Plan says where a received tree goes. Into: Dest is a directory that
// receives the roots; otherwise the single root takes Dest's name.
type Plan struct {
	Dest                 string
	Into                 bool
	Roots, Entries, Size int64
}

// Count counts what Send would send for p: entries, and bytes of
// regular files. A root that is a link is followed; links inside are not.
func Count(p string, root bool) (n, size int64, err error) {
	var st fs.FileInfo
	if root {
		st, err = os.Stat(p)
	} else {
		st, err = os.Lstat(p)
	}
	if err != nil {
		return 0, 0, err
	}
	switch {
	case st.Mode().IsRegular():
		return 1, st.Size(), nil
	case st.Mode()&fs.ModeSymlink != 0:
		return 1, 0, nil
	case !st.IsDir():
		return 0, 0, nil // devices, FIFOs and sockets are skipped
	}
	n = 1
	ents, err := os.ReadDir(p)
	if err != nil {
		return 0, 0, err
	}
	for _, e := range ents {
		cn, cs, err := Count(filepath.Join(p, e.Name()), false)
		if err != nil {
			return 0, 0, err
		}
		n += cn
		size += cs
	}
	return n, size, nil
}

// FrameWriter sends what is written as binary messages of Chunk bytes,
// the last one shorter, through one buffer it reuses.
type FrameWriter struct {
	ctx context.Context
	ws  MsgConn
	buf []byte
}

func (w *FrameWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		// A whole chunk with nothing buffered goes as it is.
		if len(w.buf) == 0 && len(p) >= Chunk {
			if err := w.ws.Write(w.ctx, websocket.MessageBinary, p[:Chunk]); err != nil {
				return 0, err
			}
			p = p[Chunk:]
			continue
		}
		if w.buf == nil {
			w.buf = make([]byte, 0, Chunk)
		}
		k := copy(w.buf[len(w.buf):Chunk], p)
		w.buf, p = w.buf[:len(w.buf)+k], p[k:]
		if len(w.buf) == Chunk {
			if err := w.ws.Write(w.ctx, websocket.MessageBinary, w.buf); err != nil {
				return 0, err
			}
			w.buf = w.buf[:0]
		}
	}
	return n, nil
}

func (w *FrameWriter) Flush() error {
	if len(w.buf) == 0 {
		return nil
	}
	err := w.ws.Write(w.ctx, websocket.MessageBinary, w.buf)
	w.buf = w.buf[:0]
	return err
}

// FrameReader reads binary messages until an empty one, which ends the
// sender's stream. It reads each message straight into the caller's
// buffer.
type FrameReader struct {
	ctx  context.Context
	ws   MsgConn
	cur  io.Reader // the message being read; nil between messages
	got  bool      // cur has given at least one byte
	done bool
}

func (r *FrameReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if r.done {
			return 0, io.EOF
		}
		if r.cur == nil {
			typ, mr, err := r.ws.Reader(r.ctx)
			if err != nil {
				return 0, err
			}
			if typ != websocket.MessageBinary {
				return 0, errors.New("a text message in a bytes stream")
			}
			r.cur, r.got = mr, false
		}
		n, err := r.cur.Read(p)
		if n > 0 {
			r.got = true
		}
		if err == io.EOF {
			if !r.got {
				r.done = true // an empty message ends the stream
			}
			r.cur = nil
			err = nil
		}
		if err != nil {
			return n, err
		}
		if n > 0 {
			return n, nil
		}
	}
}

// A tar archive terminates inside a WebSocket stream. Its final zero
// blocks can arrive before the sender has even written the empty message
// ending the stream. Closing at that point can make a successful upload
// look like a lost data connection to the sender.
func (r *FrameReader) finishUpload() error {
	if r.done {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	original := r.ctx
	r.ctx = ctx
	defer func() { r.ctx = original }()
	// POSIX tar writers may pad their last record with zeros. Bound the
	// padding and do not accept a disconnected sender as a valid marker.
	var buf [4096]byte
	for total := 0; ; {
		n, err := r.Read(buf[:])
		total += n
		if total > 1<<20 {
			return errors.New("excessive archive padding")
		}
		for _, v := range buf[:n] {
			if v != 0 {
				return errors.New("data after the archive")
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// NewFrameWriter and NewFrameReader wrap ws.
func NewFrameWriter(ctx context.Context, ws MsgConn) *FrameWriter {
	return &FrameWriter{ctx: ctx, ws: ws}
}
func NewFrameReader(ctx context.Context, ws MsgConn) *FrameReader {
	return &FrameReader{ctx: ctx, ws: ws}
}

// Send writes p to tw under name: the root followed if a link, links
// inside kept as links, other special files skipped.
func Send(tw *tar.Writer, p, name string, root bool) error {
	var st fs.FileInfo
	var err error
	if root {
		st, err = os.Stat(p)
	} else {
		st, err = os.Lstat(p)
	}
	if err != nil {
		return err
	}
	link := ""
	if st.Mode()&fs.ModeSymlink != 0 {
		if link, err = os.Readlink(p); err != nil {
			return err
		}
	} else if !st.IsDir() && !st.Mode().IsRegular() {
		return nil
	}
	h, err := tar.FileInfoHeader(st, link)
	if err != nil {
		return err
	}
	h.Name = name
	if st.IsDir() {
		h.Name += "/"
	}
	h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
	h.Format = tar.FormatPAX
	h.AccessTime, h.ChangeTime = time.Time{}, time.Time{}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	switch {
	case st.Mode().IsRegular():
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		f.Close()
		return err
	case st.IsDir():
		ents, err := os.ReadDir(p)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := Send(tw, filepath.Join(p, e.Name()), name+"/"+e.Name(), false); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- receiving --------------------------------------------------------------------

// staged is a received entry: where it waits, and its header.
type staged struct {
	rel string // slash path inside the tar
	hdr *tar.Header
}

// Receive reads a tar into a staging directory beside the destination,
// checks it against what upload_begin announced and the files already
// there, and only then moves it into place (FS-UP-002). On error nothing
// at the destination has changed.
func Receive(r io.Reader, x Plan) error {
	return receive(r, x, nil)
}

// Drop metadata can omit the byte count and does not include an entry
// count. Keep the same staging and tree checks as cp, with fixed ceilings
// for unknown counts. The caller passes a private staging destination.
type dropPlan struct {
	directory bool
	size      *int64
}

func ReceiveDrop(r io.Reader, dst string, directory bool, size *int64) error {
	plan := Plan{Roots: 1, Dest: dst, Entries: 1, Size: 1 << 32}
	if directory {
		plan.Entries = 100000
	} else if size != nil {
		if *size < 0 {
			return fmt.Errorf("negative drop size")
		}
		plan.Size = *size
	}
	return receive(r, plan, &dropPlan{directory, size})
}

func receive(r io.Reader, x Plan, drop *dropPlan) error {
	base := x.Dest
	if !x.Into {
		base = filepath.Dir(x.Dest)
	}
	stage, err := os.MkdirTemp(base, ".nemo-cp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tr := tar.NewReader(r)
	var entries, size int64
	roots := map[string]bool{}
	dirs := map[string]bool{} // directory entries staged so far
	var got []staged
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rel := strings.TrimSuffix(h.Name, "/")
		if rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) || rel != filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))) || filepath.Separator == '\\' && strings.Contains(rel, ":") {
			return fmt.Errorf("entry %q is not a clean relative path", h.Name)
		}
		top, _, _ := strings.Cut(rel, "/")
		if drop != nil && top == rel && ((h.Typeflag == tar.TypeDir) != drop.directory) {
			return fmt.Errorf("drop type mismatch")
		}
		roots[top] = true
		entries++
		if int64(len(roots)) > x.Roots || entries > x.Entries {
			return fmt.Errorf("more entries than the %d roots and %d entries announced", x.Roots, x.Entries)
		}
		p := filepath.Join(stage, filepath.FromSlash(rel))
		// An entry's parent must be a directory entry of this tar. Looking
		// at the disk instead would follow a link an earlier entry made,
		// and so write outside the stage (FS-UP-002).
		if top != rel && !dirs[path.Dir(rel)] {
			return fmt.Errorf("entry %q comes before its directory", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.Mkdir(p, 0o700); err != nil {
				return err
			}
			dirs[rel] = true
		case tar.TypeReg:
			if h.Size < 0 || h.Size > x.Size-size {
				return fmt.Errorf("more than the %d bytes announced", x.Size)
			}
			size += h.Size
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if top == rel {
				return fmt.Errorf("root %q is a link", h.Name)
			}
			if err := os.Symlink(h.Linkname, p); err != nil {
				return err
			}
		default:
			return fmt.Errorf("entry %q has type %q", h.Name, h.Typeflag)
		}
		got = append(got, staged{rel, h})
	}
	if drop != nil {
		if len(roots) != 1 || !drop.directory && drop.size != nil && size != *drop.size {
			return fmt.Errorf("drop size or item count mismatch")
		}
	} else if int64(len(roots)) != x.Roots || entries != x.Entries || size != x.Size {
		return fmt.Errorf("got %d roots, %d entries and %d bytes, not the %d, %d and %d announced", len(roots), entries, size, x.Roots, x.Entries, x.Size)
	}
	if frames, ok := r.(*FrameReader); ok && drop == nil {
		if err := frames.finishUpload(); err != nil {
			return err
		}
	}
	// Modes and times, deepest first so that a directory's time survives
	// what goes into it.
	sort.Slice(got, func(i, j int) bool { return got[i].rel > got[j].rel })
	for _, e := range got {
		p := filepath.Join(stage, filepath.FromSlash(e.rel))
		if e.hdr.Typeflag == tar.TypeSymlink {
			continue
		}
		if err := os.Chmod(p, fs.FileMode(e.hdr.Mode).Perm()); err != nil {
			return err
		}
		if !e.hdr.ModTime.IsZero() {
			_ = os.Chtimes(p, e.hdr.ModTime, e.hdr.ModTime)
		}
	}
	// Where each root goes.
	targets := map[string]string{}
	for top := range roots {
		if x.Into {
			targets[top] = filepath.Join(x.Dest, top)
		} else {
			targets[top] = x.Dest
		}
	}
	for top, t := range targets {
		if err := conflicts(filepath.Join(stage, top), t); err != nil {
			return err
		}
	}
	for top, t := range targets {
		if err := place(filepath.Join(stage, top), t); err != nil {
			return err
		}
	}
	return nil
}

// conflicts finds a file where a directory would go, or the reverse.
func conflicts(src, dst string) error {
	ss, err := os.Lstat(src)
	if err != nil {
		return err
	}
	ds, err := os.Lstat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if ss.IsDir() != ds.IsDir() {
		return fmt.Errorf("%s: a file and a directory would swap places", dst)
	}
	if !ss.IsDir() {
		return nil
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := conflicts(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// place moves a staged tree to dst, merging into a directory already
// there and replacing files.
func place(src, dst string) error {
	ss, err := os.Lstat(src)
	if err != nil {
		return err
	}
	ds, err := os.Lstat(dst)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !ds.IsDir()) {
		return os.Rename(src, dst)
	} else if err != nil {
		return err
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := place(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	_ = os.Chmod(dst, ss.Mode().Perm())
	_ = os.Chtimes(dst, ss.ModTime(), ss.ModTime())
	return nil
}
