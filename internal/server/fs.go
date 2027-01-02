// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/xfer"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// fs blocks (spec/features/020-files, FS-*): a session's handle on the
// server's files, which copies them to and from clients over
// rex.data.bytes.v1 as tar streams.

const (
	FSFlavor  = "com.superlogical.fs.fs"
	FSCreator = "com.superlogical.fs"

	// closeBrokeRule ends a bytes stream whose content was refused.
	closeBrokeRule  = websocket.StatusCode(4006)
	reasonBrokeRule = "data stream broke a rule"
)

type fsBlock struct {
	dir string // absolute
}

// fsXfer is what a bytes ticket carries out.
type fsXfer struct {
	item   *itemTransfer
	upload bool
	// Upload: where the roots go; into says dest is a directory that
	// receives them, otherwise the single root takes dest's name.
	dest                 string
	into                 bool
	roots, entries, size int64
	// Download: the roots, absolute, and whether directories are walked.
	paths     []string
	recursive bool
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "/"
	}
	return h
}

// expandHome reads a leading ~ as the server's home directory.
func expandHome(p string) string {
	if p == "~" {
		return homeDir()
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(homeDir(), rest)
	}
	return p
}

// newFSBlock makes an fs block (FS-BLOCK-001).
func newFSBlock(raw json.RawMessage) (*fsBlock, error) {
	var opts struct {
		WorkingDir *string `json:"working_dir"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return nil, fmt.Errorf("options: %v", err)
		}
	}
	dir := "~"
	if opts.WorkingDir != nil && *opts.WorkingDir != "" {
		dir = *opts.WorkingDir
	}
	if !filepath.IsAbs(dir) && dir != "~" && !strings.HasPrefix(dir, "~/") {
		return nil, fmt.Errorf("working_dir: %q is not an absolute path and does not start with ~", dir)
	}
	dir = filepath.Clean(expandHome(dir))
	st, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("working_dir: %v", err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("working_dir: %s is not a directory", dir)
	}
	return &fsBlock{dir: dir}, nil
}

// resolve turns a path the client gave into an absolute one: relative to
// the block's directory, ~ being the home directory.
func (f *fsBlock) resolve(p string) string {
	if filepath.Separator == '\\' {
		// Rex clients also accept Windows paths in the form used by
		// file URLs. A rooted path without a drive uses the home volume.
		p = filepath.ToSlash(p)
		switch {
		case strings.HasPrefix(p, "/") && len(p) >= 4 && p[2:4] == ":/" && filepath.IsAbs(p[1:]):
			p = p[1:]
		case strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//"):
			p = filepath.VolumeName(homeDir()) + p
		}
	}
	p = expandHome(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(f.dir, p)
	}
	return filepath.Clean(p)
}

var reUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func checkRef(ref, prefix string) *proto.Error {
	rest, ok := strings.CutPrefix(ref, prefix+":")
	if !ok {
		return proto.Errorf("bad_request", "ref %q does not start with %q", ref, prefix+":")
	}
	if !reUUID.MatchString(rest) {
		return proto.Errorf("bad_request", "ref %q does not end with a UUID in canonical form", ref)
	}
	return nil
}

func notFound(err error) *proto.Error {
	if errors.Is(err, fs.ErrNotExist) {
		return proto.Errorf("not_found", "not found: %v", err)
	}
	return proto.Errorf("bad_request", "%v", err)
}

// fsMethod runs a method of an fs block (FS-UP-001, FS-DOWN-001).
func (s *Server) fsMethod(c *conn, sessID string, b *Block, method string, raw json.RawMessage) (any, *proto.Error) {
	f := b.fs
	if b.Flavor == BrowserFlavor && b.term != nil && b.term.ui != nil {
		f = &fsBlock{dir: b.term.ui.directory()}
	}
	switch method {
	case "upload_begin":
		var a struct {
			Ref     string `json:"ref"`
			Path    string `json:"path"`
			Roots   *int64 `json:"roots"`
			Entries *int64 `json:"entries"`
			Size    *int64 `json:"size"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if a.Roots == nil || a.Entries == nil || a.Size == nil {
			return nil, proto.Errorf("bad_request", "roots, entries and size are required")
		}
		if perr := checkRef(a.Ref, "upload"); perr != nil {
			return nil, perr
		}
		if *a.Roots < 1 || *a.Entries < *a.Roots || *a.Size < 0 {
			return nil, proto.Errorf("bad_request", "roots %d, entries %d and size %d do not describe a tar with something in it", *a.Roots, *a.Entries, *a.Size)
		}
		x := &fsXfer{upload: true, roots: *a.Roots, entries: *a.Entries, size: *a.Size}
		x.dest = f.resolve(a.Path)
		st, err := os.Stat(x.dest)
		switch {
		case err == nil && st.IsDir():
			x.into = true
		case err == nil || errors.Is(err, fs.ErrNotExist):
			if strings.HasSuffix(filepath.ToSlash(a.Path), "/") {
				return nil, proto.Errorf("bad_request", "%s: is not a directory", x.dest)
			}
			if *a.Roots > 1 {
				return nil, proto.Errorf("bad_request", "%s: is not a directory, and %d sources cannot share one name", x.dest, *a.Roots)
			}
			if err != nil {
				parent := filepath.Dir(x.dest)
				if pst, perr := os.Stat(parent); perr != nil {
					return nil, notFound(perr)
				} else if !pst.IsDir() {
					return nil, proto.Errorf("bad_request", "%s: is not a directory", parent)
				}
			}
		default:
			return nil, notFound(err)
		}
		tk := s.bytesTicket(c, sessID, b.ID, a.Ref, x)
		return tk.response(o("path", x.dest)), nil
	case "download_begin":
		var a struct {
			Ref       string   `json:"ref"`
			Paths     []string `json:"paths"`
			Recursive bool     `json:"recursive"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if perr := checkRef(a.Ref, "download"); perr != nil {
			return nil, perr
		}
		if len(a.Paths) == 0 {
			return nil, proto.Errorf("bad_request", "paths is empty")
		}
		x := &fsXfer{recursive: a.Recursive}
		for _, p := range a.Paths {
			abs := f.resolve(p)
			matches := []string{abs}
			if strings.ContainsAny(abs, "*?[") {
				m, err := filepath.Glob(abs)
				if err != nil {
					return nil, proto.Errorf("bad_request", "%s: %v", abs, err)
				}
				if len(m) == 0 {
					return nil, proto.Errorf("not_found", "not found: %s matches nothing", abs)
				}
				matches = m
			}
			for _, m := range matches {
				st, err := os.Stat(m)
				if err != nil {
					return nil, notFound(err)
				}
				switch {
				case st.IsDir() && !a.Recursive:
					return nil, proto.Errorf("bad_request", "%s: is a directory; copying one needs recursion", m)
				case !st.IsDir() && !st.Mode().IsRegular():
					return nil, proto.Errorf("bad_request", "%s: is not a file or a directory, so it cannot be copied", m)
				}
				x.paths = append(x.paths, m)
			}
		}
		x.roots = int64(len(x.paths))
		for _, p := range x.paths {
			n, size, err := xfer.Count(p, true)
			if err != nil {
				return nil, notFound(err)
			}
			x.entries += n
			x.size += size
		}
		tk := s.bytesTicket(c, sessID, b.ID, a.Ref, x)
		return tk.response(o("roots", x.roots, "entries", x.entries, "size", x.size)), nil
	}
	return nil, proto.Errorf("method_not_found", "method not found: %q", method)
}

func (s *Server) bytesTicket(c *conn, sessID, blockID, ref string, x *fsXfer) *ticket {
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := s.newTicket(c, &Session{ID: sessID}, blockID, ref, proto.DataBytes)
	tk.xfer = x
	return tk
}

// serveBytes runs rex.data.bytes.v1 for a transfer (FS-DATA-001).
func (s *Server) serveBytes(ctx context.Context, ws *websocket.Conn, tk *ticket) {
	x := tk.xfer
	if !tk.writeAccept(ctx, ws) {
		return
	}
	ws.SetReadLimit(proto.MaxMessageBytes * 16)
	if x.item != nil {
		if err := s.streamItem(ctx, ws, x.item); err != nil {
			s.log.Warn("file transfer failed", "err", err)
			ws.Close(closeBrokeRule, reasonBrokeRule)
		} else {
			ws.Close(websocket.StatusNormalClosure, "")
		}
		return
	}
	if x.upload {
		// This side sends nothing: its stream ends at once.
		if err := ws.Write(ctx, websocket.MessageBinary, nil); err != nil {
			ws.CloseNow()
			return
		}
		plan := xfer.Plan{Dest: x.dest, Into: x.into, Roots: x.roots, Entries: x.entries, Size: x.size}
		if err := xfer.Receive(xfer.NewFrameReader(ctx, ws), plan); err != nil {
			slog.Warn("upload refused", "dest", x.dest, "err", err)
			ws.Close(closeBrokeRule, reasonBrokeRule)
			return
		}
		ws.Close(websocket.StatusNormalClosure, "")
		return
	}
	// The client sends nothing; its empty message may come at any time.
	go func() {
		_, _ = io.Copy(io.Discard, xfer.NewFrameReader(ctx, ws))
	}()
	w := xfer.NewFrameWriter(ctx, ws)
	tw := tar.NewWriter(w)
	var err error
	for _, p := range x.paths {
		if err = xfer.Send(tw, p, filepath.Base(p), true); err != nil {
			break
		}
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = ws.Write(ctx, websocket.MessageBinary, nil)
	}
	if err != nil {
		slog.Warn("download failed", "err", err)
		ws.Close(websocket.StatusInternalError, "data provider failed")
		return
	}
	ws.Close(websocket.StatusNormalClosure, "")
}

// writeAccept answers a data connection's HELLO with ACCEPT
// (DATA-HS-001/002), reporting whether it went out.
func (tk *ticket) writeAccept(ctx context.Context, ws *websocket.Conn) bool {
	acc := tk.accept()
	if err := ws.Write(ctx, websocket.MessageBinary, acc.Marshal()); err != nil {
		ws.CloseNow()
		return false
	}
	return true
}
