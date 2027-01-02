// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	"github.com/bbotella/NemoTerminal/internal/xfer"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

type dropItem struct {
	blockui.Item
	Data []byte `json:"data,omitempty"`
	Ref  string `json:"ref,omitempty"`
}

// One-use, short-lived, scoped to the requesting user and block. Files
// are opened only after the stream handshake has succeeded.
type itemTransfer struct {
	remote                *remoteTransfer
	uid                   int
	sid, bid              string
	until                 time.Time
	name, path            string
	upload                bool
	archive, folder, text bool
	batch                 *dropBatch
	index                 int
	directory             string
	size                  *int64
	target                *Block
}

func (s *Server) prepareItem(c *conn, sid string, b *Block, x *itemTransfer) string {
	if c == nil {
		return ""
	}
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	prefix := "drag:"
	if x.upload {
		prefix = "drop:"
	}
	ref := prefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf[:])
	x.uid, x.sid, x.bid, x.until = c.principal.UID, sid, b.ID, time.Now().Add(ticketLifetime)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]*itemTransfer{}
	}
	for k, old := range s.items {
		if time.Now().After(old.until) {
			delete(s.items, k)
		}
	}
	if len(s.items) >= 4096 {
		return ""
	}
	s.items[ref] = x
	return ref
}

func (s *Server) dragItems(c *conn, sid string, b *Block, items []blockui.Item) (any, *proto.Error) {
	if s.cfg.NoFS || c == nil {
		return nil, proto.Errorf("refused", "file transfer is disabled")
	}
	out := []obj{}
	for _, it := range items {
		ref := s.prepareItem(c, sid, b, &itemTransfer{path: it.Path, size: it.Size, archive: true, folder: it.Kind == "directory"})
		if ref == "" {
			return nil, proto.Errorf("conflict", "too many pending transfers")
		}
		e := o("kind", it.Kind, "name", it.Name)
		if it.Size != nil {
			e = append(e, o("mime", it.MIME, "size", *it.Size)...)
		}
		out = append(out, append(e, o("path", it.Path, "ref", ref)...))
	}
	return o("items", out), nil
}

func simpleName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.ContainsAny(name, "/\x00")
}

func dropWord(t *termBlock, path string) string {
	name := t.shellKind
	if t.cmd != nil {
		program := filepath.Base(t.cmd.Path)
		if pid := t.foreground(); pid > 0 {
			if fg := procName(pid); fg != "" {
				program = fg
			}
		}
		switch strings.ToLower(strings.TrimPrefix(program, "-")) {
		case "pwsh", "powershell", "powershell.exe", "pwsh.exe":
			name = "powershell"
		case "nu", "nu.exe", "nushell":
			name = "nu"
		case "cmd", "cmd.exe":
			name = "cmd"
		}
	}
	return quoteDrop(name, path)
}

func quoteDrop(kind, path string) string {
	if strings.IndexFunc(path, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("/._-+,@:", r)
	}) < 0 {
		return path
	}
	switch kind {
	case "powershell":
		return "'" + strings.ReplaceAll(path, "'", "''") + "'"
	case "nu":
		if !strings.Contains(path, "'") {
			return "'" + path + "'"
		}
		return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r").Replace(path) + "\""
	case "cmd":
		return "\"" + strings.ReplaceAll(path, "\"", "\"\"") + "\""
	}
	if strings.ContainsAny(path, "\r\n") {
		return shellLine(kind, []string{path})
	}
	var out strings.Builder
	for _, r := range path {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("/._-+,@:", r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

func pasteFiles(t *termBlock, paths []string) *proto.Error {
	var words []string
	for _, path := range paths {
		words = append(words, dropWord(t, path))
	}
	if len(words) > 0 {
		if _, err := t.write(pasteBytes(strings.Join(words, " ")+" ", t.modesOn(2004)[2004])); err != nil {
			return proto.Errorf("block_unavailable", "%v", err)
		}
	}
	return nil
}

// A drop may contain both paths that are already here and transfers
// that finish out of order. Deliver the complete selection once.
type dropBatch struct {
	mu        sync.Mutex
	target    *Block
	paths     []string
	remaining int
}

func (d *dropBatch) finish(index int, path string) *proto.Error {
	d.mu.Lock()
	if index >= 0 {
		d.paths[index] = path
		d.remaining--
	}
	wait := d.remaining > 0
	d.mu.Unlock()
	if wait {
		return nil
	}
	switch d.target.Creator {
	case TerminalCreator:
		return pasteFiles(d.target.term, d.paths)
	case ViewerCreator:
		items := make([]blockui.Item, 0, len(d.paths))
		for _, p := range d.paths {
			it, err := blockui.Inspect(p)
			if err != nil {
				return blockui.FileErr(err)
			}
			items = append(items, it)
		}
		_, e := d.target.term.ui.method(nil, "open", rawJSON(o("items", items)))
		return e
	case FSCreator:
		_, e := d.target.term.ui.method(nil, "reload", rawJSON(o()))
		return e
	}
	return nil
}

const maxDropText = 2 << 20

func (s *Server) pasteDropText(b *Block, data []byte) *proto.Error {
	if len(data) > maxDropText {
		return proto.Errorf("too_large", "text drop exceeds 2 MiB")
	}
	if b.Creator == TerminalCreator {
		if _, err := b.term.write(pasteBytes(string(data), b.term.modesOn(2004)[2004])); err != nil {
			return proto.Errorf("block_unavailable", "%v", err)
		}
		return nil
	}
	if b.Creator != ViewerCreator {
		return proto.Errorf("refused", "this block cannot accept text")
	}
	if s.cfg.NoFS {
		return proto.Errorf("refused", "file access is disabled")
	}
	dir, err := s.uploadDir()
	if err != nil {
		return blockui.FileErr(err)
	}
	path := filepath.Join(dir, "paste.txt")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return blockui.FileErr(err)
	}
	_, e := b.term.ui.method(nil, "open", rawJSON(o("items", []blockui.Item{{Kind: "file", Path: path}})))
	return e
}

func (s *Server) drop(c *conn, sid string, b *Block, raw json.RawMessage) (any, *proto.Error) {
	var a struct {
		Items []dropItem
		At    *blockui.Point
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if len(a.Items) == 0 {
		return o(), nil
	}
	if len(a.Items) > 4096 {
		return nil, proto.Errorf("too_large", "too many items")
	}
	if it := a.Items[0]; len(a.Items) == 1 && it.MIME == "text/plain" && it.Kind != "file" && it.Kind != "directory" {
		if it.Size != nil && (*it.Size > maxDropText || *it.Size < 0) {
			return nil, proto.Errorf("too_large", "invalid text size")
		}
		if it.Data != nil {
			if e := s.pasteDropText(b, it.Data); e != nil {
				return nil, e
			}
			return o(), nil
		}
		if b.Creator != TerminalCreator && b.Creator != ViewerCreator {
			return nil, proto.Errorf("refused", "this block cannot accept text")
		}
		ref := s.prepareItem(c, sid, b, &itemTransfer{target: b, upload: true, text: true, archive: true, size: it.Size})
		if ref == "" {
			return nil, proto.Errorf("conflict", "too many pending transfers")
		}
		return o("send", []obj{o("item", 0, "ref", ref)}), nil
	}
	if s.cfg.NoFS {
		return nil, proto.Errorf("refused", "file transfer is disabled")
	}
	group := &dropBatch{target: b, paths: make([]string, len(a.Items))}
	var pending []int
	for i, it := range a.Items {
		if it.Kind != "file" && it.Kind != "directory" {
			return nil, proto.Errorf("refused", "item %d is not a file or directory", i)
		}
		if it.Name != "" && !simpleName(it.Name) {
			return nil, proto.Errorf("bad_request", "item %d: expected a single file name", i)
		}
		if it.Size != nil && *it.Size < 0 {
			return nil, proto.Errorf("bad_request", "negative size")
		}
		if filepath.IsAbs(it.Path) && (it.HostID == "" || it.HostID == s.hostID) {
			if st, err := os.Stat(it.Path); err == nil && (st.IsDir() || st.Mode().IsRegular()) {
				group.paths[i] = it.Path
				continue
			}
		}
		if it.Name == "" {
			return nil, proto.Errorf("refused", "a file has no name")
		}
		pending = append(pending, i)
	}
	var dir string
	if b.Creator == FSCreator {
		dir = b.term.ui.dropTarget(a.At)
		for _, path := range group.paths {
			if path == "" {
				continue
			}
			if err := b.term.ui.copyHere(path, dir); err != nil {
				return nil, blockui.FileErr(err)
			}
		}
	}
	group.remaining = len(pending)
	if group.remaining == 0 {
		if e := group.finish(-1, ""); e != nil {
			return nil, e
		}
		return o(), nil
	}
	var send []obj
	for _, i := range pending {
		it := a.Items[i]
		x := &itemTransfer{
			target:    b,
			upload:    true,
			name:      it.Name,
			size:      it.Size,
			archive:   true,
			folder:    it.Kind == "directory",
			batch:     group,
			index:     i,
			directory: dir,
		}
		ref := s.prepareItem(c, sid, b, x)
		if ref == "" {
			return nil, proto.Errorf("conflict", "too many pending transfers")
		}
		send = append(send, o("item", i, "ref", ref))
	}
	return o("send", send), nil
}

func (p *panel) directory() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if b, ok := p.model.(*blockui.Browser); ok {
		return b.Dir
	}
	return ""
}

func (p *panel) dropTarget(at *blockui.Point) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startLocked()
	if m, ok := p.model.(*blockui.Browser); ok {
		return m.DropDirectory(at)
	}
	return ""
}

func (p *panel) copyHere(path, dir string) error {
	if dir == "" {
		return fmt.Errorf("browser not ready")
	}
	dst := filepath.Join(dir, filepath.Base(path))
	if filepath.Clean(path) == dst {
		return nil
	}
	if err := blockui.CopyExclusive(path, dst); err != nil {
		return err
	}
	_, e := p.method(nil, "reload", rawJSON(o()))
	if e != nil {
		return e
	}
	return nil
}

func (s *Server) uploadDir() (string, error) {
	dir := s.cfg.StateDir
	if dir == "" {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "uploads", s.instanceID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, "drop-")
}

func (s *Server) streamItem(ctx context.Context, ws *websocket.Conn, x *itemTransfer) error {
	if !x.upload {
		go func() { _, _ = io.Copy(io.Discard, xfer.NewFrameReader(ctx, ws)) }()
		w := xfer.NewFrameWriter(ctx, ws)
		if x.archive {
			tw := tar.NewWriter(w)
			if err := xfer.Send(tw, x.path, filepath.Base(x.path), true); err != nil {
				return err
			}
			if err := tw.Close(); err != nil {
				return err
			}
		} else {
			f, err := os.OpenFile(x.path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil || !st.Mode().IsRegular() {
				return fmt.Errorf("not a file")
			}
			if _, err = io.CopyN(w, f, st.Size()); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return err
		}
		return ws.Write(ctx, websocket.MessageBinary, nil)
	}
	if err := ws.Write(ctx, websocket.MessageBinary, nil); err != nil {
		return err
	}
	r := xfer.NewFrameReader(ctx, ws)
	if x.text {
		tr := tar.NewReader(r)
		h, err := tr.Next()
		if err != nil || h.Typeflag != tar.TypeReg || h.Size < 0 || h.Size > maxDropText || x.size != nil && *x.size != h.Size {
			return fmt.Errorf("invalid text drop")
		}
		body, err := io.ReadAll(io.LimitReader(tr, maxDropText+1))
		if err != nil {
			return err
		}
		if _, err := tr.Next(); err != io.EOF {
			return fmt.Errorf("expected a single text item")
		}
		if e := s.pasteDropText(x.target, body); e != nil {
			return e
		}
		return nil
	}
	dir := x.directory
	if dir == "" && x.target.Creator == TerminalCreator {
		t := x.target.term
		if t.cmd != nil && t.cmd.Process != nil && len(t.cmd.Args) == 1 && t.foreground() == t.cmd.Process.Pid {
			name := strings.TrimPrefix(filepath.Base(t.cmd.Path), "-")
			if isShell(name) || name == "nu" || name == "pwsh" {
				dir = t.cwd(nil)
			}
		}
	}
	if dir == "" {
		var err error
		dir, err = s.uploadDir()
		if err != nil {
			return err
		}
	}
	stage, err := os.MkdirTemp(dir, ".receiving-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	file := filepath.Join(stage, "data")
	if x.archive {
		if err := xfer.ReceiveDrop(r, file, x.folder, x.size); err != nil {
			return err
		}
	} else {
		if x.size == nil || *x.size < 0 || *x.size == 1<<63-1 {
			return fmt.Errorf("invalid file size")
		}
		f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		n, err := io.Copy(f, io.LimitReader(r, *x.size+1))
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if n != *x.size {
			return fmt.Errorf("upload size mismatch")
		}
	}
	dst, err := blockui.PublishDrop(file, dir, x.name, x.folder)
	if err != nil {
		return err
	}
	_ = os.Remove(stage) // do not include the staging directory in the reload
	if x.batch != nil {
		if e := x.batch.finish(x.index, dst); e != nil {
			return e
		}
	} else if x.target.Creator == TerminalCreator {
		if e := pasteFiles(x.target.term, []string{dst}); e != nil {
			return e
		}
	}
	return nil
}

func (s *Server) terminalFiles(c *conn, sid string, b *Block, m string, raw json.RawMessage) (any, *proto.Error) {
	if s.cfg.NoFS {
		return nil, proto.Errorf("refused", "file transfer is disabled")
	}
	var a struct {
		Path, Ref, Name, Prefix string
		Files                   bool
		Limit                   int
		Size                    *int64
		IfNoneMatch             string `json:"if_none_match"`
	}
	if e := decode(raw, &a); e != nil {
		return nil, e
	}
	dir := b.term.cwd(nil)
	if dir == "" {
		dir = homeDir()
	}
	path := blockui.Expand(a.Path, dir)
	if m == "list_dir" {
		limit := a.Limit
		if limit <= 0 {
			limit = 1000
		}
		limit = min(10000, limit)
		entries := []obj{}
		status := "ok"
		more := false
		f, err := clientcore.OpenDir(path)
		if err != nil {
			switch {
			case os.IsNotExist(err):
				status = "missing"
			case os.IsPermission(err):
				status = "denied"
			default:
				status = "not_dir"
			}
		} else {
			defer f.Close()
			for !more {
				batch, err := f.ReadDir(256)
				for _, x := range batch {
					if !strings.HasPrefix(x.Name(), a.Prefix) {
						continue
					}
					link := x.Type()&os.ModeSymlink != 0
					isDir := x.IsDir()
					if link {
						st, err := os.Stat(filepath.Join(path, x.Name()))
						if err != nil {
							continue
						}
						isDir = st.IsDir()
					}
					if !isDir && !a.Files {
						continue
					}
					if len(entries) >= limit {
						more = true
						break
					}
					e := o("name", x.Name())
					if link {
						e = append(e, kv{"symlink", true})
					}
					if !isDir {
						e = append(e, kv{"file", true})
					}
					entries = append(entries, e)
				}
				if err != nil {
					break
				}
			}
		}
		return o("path", path, "home", homeDir(), "status", status, "entries", entries, "truncated", more), nil
	}
	upload := m == "upload_begin"
	if e := checkRef(a.Ref, strings.TrimSuffix(m, "_begin")); e != nil {
		return nil, e
	}
	x := &itemTransfer{upload: upload, path: path, target: b, size: a.Size, name: a.Name}
	meta := o()
	if upload {
		if !simpleName(a.Name) || a.Size == nil || *a.Size < 0 {
			return nil, proto.Errorf("bad_request", "upload needs a file name and size")
		}
	} else {
		st, err := os.Stat(path)
		if err != nil {
			return nil, notFound(err)
		}
		if !st.Mode().IsRegular() {
			return nil, proto.Errorf("bad_request", "not a regular file")
		}
		meta = o("path", path, "name", st.Name(), "size", st.Size(), "modified_at", st.ModTime().Format(time.RFC3339Nano))
	}
	tk := s.bytesTicket(c, sid, b.ID, a.Ref, &fsXfer{item: x})
	return tk.response(meta), nil
}
