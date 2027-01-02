// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/internal/xfer"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// nemo cp (spec/features/020-files, CP-*): copies between this machine and
// a server through an fs block.

type cpArg struct {
	raw    string
	remote bool
	label  string // a host label before the colon, or ""
	path   string
}

// splitCpArgs tells server paths from local ones (CP-ARGS-001): a leading
// colon, or a known host's label before the colon.
func (g *globals) splitCpArgs(ctx context.Context, args []string) ([]cpArg, error) {
	var labels map[string]bool
	out := make([]cpArg, len(args))
	for i, a := range args {
		out[i] = cpArg{raw: a, path: a}
		if rest, ok := strings.CutPrefix(a, ":"); ok {
			out[i].remote, out[i].path = true, rest
			continue
		}
		j := strings.Index(a, ":")
		if j <= 0 || filepath.VolumeName(a) != "" || strings.ContainsAny(a[:j], `/\`) {
			continue
		}
		if labels == nil {
			labels = map[string]bool{}
			if c, _, err := g.dialHome(ctx); err == nil {
				if l, err := fetchHosts(ctx, c); err == nil {
					for _, h := range l.Hosts {
						labels[strings.ToLower(h.Label)] = true
					}
				}
				c.Close()
			}
		}
		if labels[strings.ToLower(a[:j])] {
			out[i] = cpArg{raw: a, remote: true, label: a[:j], path: a[j+1:]}
		}
	}
	return out, nil
}

// localCount checks a local source and counts what it holds (CP-ARGS-002).
func localCount(p string, recursive bool) (n, size int64, err error) {
	st, err := os.Stat(p)
	if err != nil {
		return 0, 0, err
	}
	switch {
	case st.IsDir() && !recursive:
		return 0, 0, exitErr(exitUsage, fmt.Errorf("%s: is a directory; copying one needs recursion", p))
	case !st.IsDir() && !st.Mode().IsRegular():
		return 0, 0, exitErr(exitUsage, fmt.Errorf("%s: is not a file or a directory, so it cannot be copied", p))
	}
	return xfer.Count(p, true)
}

func newCpCmd(g *globals) *cobra.Command {
	var recursive, progress bool
	var session string
	c := &cobra.Command{
		Use:   "cp [-r] SOURCE... DEST",
		Short: "Move copies of files between here and a server",
		Long: `Copy files or directories to a server, or from one. Mark each server path with a leading colon
(":notes.txt"), or with a host's label and a colon ("build:src/") to reach that host instead of
the one -S names. Either every source is on the server or the destination is. A server path that is
not absolute starts from your home there, as does one beginning with ~. A server path may
hold the patterns *, ? and [...]. Quote them for your shell. On a Windows server
:/D:/data names the data folder on D. A single leading slash uses your home drive.

As with cp, sources go inside a destination that is a directory; otherwise the single source
takes the destination's name. Files replace files and directories merge; a file meeting a
directory ends the copy with nothing touched. Everything arrives first and is then moved into
place, so a failed copy changes nothing. Modes and modification times travel, owners stay
behind. Links named as sources are followed; within a directory a link is copied as a link, and special
files there (devices, pipes, sockets) are skipped. Directories need -r.

The server does the copy in an fs block it makes in the session (-s, else the usual one) and
closes when done.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			ps, err := g.splitCpArgs(ctx, args)
			if err != nil {
				return err
			}
			srcs, dst := ps[:len(ps)-1], ps[len(ps)-1]
			remoteSrcs := 0
			for _, s := range srcs {
				if s.remote {
					remoteSrcs++
				}
			}
			switch {
			case dst.remote && remoteSrcs > 0:
				return exitErr(exitUsage, errors.New("the sources and the destination are all on a server; nemo cp copies between this machine and one server"))
			case !dst.remote && remoteSrcs == 0:
				return exitErr(exitUsage, errors.New(`no path is on a server; start a server path with a colon, as in ":notes.txt"`))
			case remoteSrcs > 0 && remoteSrcs < len(srcs):
				return exitErr(exitUsage, errors.New("some sources are on the server and some here; copy each way separately"))
			}
			for _, p := range ps {
				if p.label != "" && g.serverValue() != "" {
					return exitErr(exitUsage, fmt.Errorf("the server is already %s, and %q names host %s as well; keep one, writing the path as :PATH", g.serverValue(), p.raw, p.label))
				}
			}
			label := dst.label
			if !dst.remote {
				label = srcs[0].label
				for _, s := range srcs {
					if !strings.EqualFold(s.label, label) {
						return exitErr(exitUsage, errors.New("the sources are on different servers; nemo cp reaches one at a time"))
					}
				}
			}
			cp := &copier{g: g, recursive: recursive, progress: progress}
			if dst.remote {
				return cp.upload(ctx, label, session, srcs, dst)
			}
			return cp.download(ctx, label, session, srcs, dst)
		},
	}
	f := c.Flags()
	f.BoolVarP(&recursive, "recursive", "r", false, "copy directories with all they hold")
	f.BoolVar(&progress, "progress", false, "report the bytes copied so far on standard error")
	f.StringVarP(&session, "session", "s", "", "make the copy's fs block in `SESSION`")
	return c
}

type copier struct {
	g                   *globals
	recursive, progress bool
	done, total         atomic.Int64
}

// open connects, finds the session and makes the fs block (CP-BLOCK-001).
func (cp *copier) open(ctx context.Context, label, session string) (*clientcore.Conn, string, string, error) {
	var c *clientcore.Conn
	var err error
	if label != "" {
		dctx, cancel := context.WithTimeout(ctx, cp.g.timeout)
		c, err = cp.g.dialLabel(dctx, label)
		cancel()
	} else {
		c, err = cp.g.dial(ctx, true)
	}
	if err != nil {
		return nil, "", "", err
	}
	rctx, cancel := cp.g.ctx(ctx)
	defer cancel()
	sid, err := cp.session(rctx, c, session)
	if err == nil {
		err = attach(rctx, c, sid)
	}
	var created struct {
		BlockID string `json:"block_id"`
	}
	if err == nil {
		err = c.Call(rctx, "session.new_block", map[string]any{
			"session_id": sid, "flavor": "com.superlogical.fs.fs", "options": map[string]any{"working_dir": "~"}, "label": "nemo cp",
		}, &created)
	}
	if err != nil {
		c.Close()
		return nil, "", "", err
	}
	return c, sid, created.BlockID, nil
}

// session is -s, else the one the server picks, else the first one listed.
func (cp *copier) session(ctx context.Context, c *clientcore.Conn, flag string) (string, error) {
	r, err := resolve(ctx, c, []string{"session"}, flag, "")
	if err != nil {
		return "", err
	}
	if r.Status == "resolved" {
		return r.Target.SessionID, nil
	}
	if flag != "" {
		return resolveSession(ctx, c, flag)
	}
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	if err := c.Call(ctx, "session.list", map[string]any{}, &list); err != nil {
		return "", err
	}
	if len(list.Sessions) == 0 {
		return "", exitErr(exitTarget, errors.New("the server has no session to hold the copy's block; create one with nemo new"))
	}
	return list.Sessions[0].SessionID, nil
}

func (cp *copier) closeBlock(c *clientcore.Conn, sid, bid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.Call(ctx, "block.close", map[string]any{"session_id": sid, "block_id": bid}, nil)
	c.Close()
}

func (cp *copier) method(ctx context.Context, c *clientcore.Conn, sid, bid, name string, args map[string]any, out any) error {
	rctx, cancel := cp.g.ctx(ctx)
	defer cancel()
	return c.Call(rctx, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": name, "args": args}, out)
}

// report prints progress every so often until stop is closed.
func (cp *copier) report(stop <-chan struct{}) {
	if !cp.progress {
		return
	}
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	show := func() {
		d, all := cp.done.Load(), cp.total.Load()
		pct := 100
		if all > 0 {
			pct = int(d * 100 / all)
		}
		fmt.Fprintf(cp.g.stderr, "\r%d of %d bytes (%d%%)", d, all, pct)
	}
	for {
		select {
		case <-stop:
			show()
			fmt.Fprintln(cp.g.stderr)
			return
		case <-t.C:
			show()
		}
	}
}

type countingWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) { c.n.Add(int64(len(p))); return c.w.Write(p) }

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// upload sends local sources to the server (CP-UP-001).
func (cp *copier) upload(ctx context.Context, label, session string, srcs []cpArg, dst cpArg) error {
	var entries, size int64
	for _, s := range srcs {
		n, sz, err := localCount(s.path, cp.recursive)
		if err != nil {
			return err
		}
		entries += n
		size += sz
	}
	c, sid, bid, err := cp.open(ctx, label, session)
	if err != nil {
		return err
	}
	defer cp.closeBlock(c, sid, bid)
	var began struct {
		Ticket string `json:"ticket"`
		Path   string `json:"path"`
	}
	args := map[string]any{"ref": "upload:" + uuid.NewString(), "path": dst.path, "roots": len(srcs), "entries": entries, "size": size}
	if err := cp.method(ctx, c, sid, bid, "upload_begin", args, &began); err != nil {
		return err
	}
	dc, err := c.OpenBytes(ctx, began.Ticket)
	if err != nil {
		return err
	}
	ws := dc.WS()
	// The server sends nothing; read until it closes, which says how the
	// copy went.
	closed := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, xfer.NewFrameReader(ctx, ws))
		for err == nil {
			_, _, err = ws.Read(ctx)
		}
		closed <- err
	}()
	cp.total.Store(size)
	stop := make(chan struct{})
	reported := make(chan struct{})
	go func() { cp.report(stop); close(reported) }()
	fw := xfer.NewFrameWriter(ctx, ws)
	tw := tar.NewWriter(countingWriter{fw, &cp.done})
	for _, s := range srcs {
		if err = xfer.Send(tw, s.path, filepath.Base(filepath.Clean(s.path)), true); err != nil {
			break
		}
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = fw.Flush()
	}
	if err == nil {
		err = ws.Write(ctx, websocket.MessageBinary, nil) // ends this side's stream
	}
	close(stop)
	<-reported
	var cerr error
	if err != nil {
		// A server that refuses what it got closes the stream while this
		// side may still be writing; the close, when one came, says why.
		select {
		case cerr = <-closed:
		case <-time.After(2 * time.Second):
		}
		if clientcore.CloseCode(cerr) <= 0 {
			dc.Close()
			return err
		}
	} else {
		cerr = <-closed
	}
	switch clientcore.CloseCode(cerr) {
	case 1000:
		return nil
	case 4006:
		return fmt.Errorf("the server refused the upload to %s: a file would have met a directory, or what arrived did not match what was announced (the server's log says which); nothing was changed", began.Path)
	}
	return fmt.Errorf("the upload to %s failed: %v", began.Path, cerr)
}

// download fetches server sources here (CP-DOWN-001).
func (cp *copier) download(ctx context.Context, label, session string, srcs []cpArg, dst cpArg) error {
	dest, err := filepath.Abs(dst.path)
	if err != nil {
		return err
	}
	st, statErr := os.Stat(dest)
	isDir := statErr == nil && st.IsDir()
	if !isDir && (strings.HasSuffix(filepath.ToSlash(dst.path), "/") || dst.path == "." || dst.path == "..") {
		return exitErr(exitUsage, fmt.Errorf("%s: is not a directory", dest))
	}
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	if !isDir {
		if pst, err := os.Stat(filepath.Dir(dest)); err != nil {
			return err
		} else if !pst.IsDir() {
			return exitErr(exitUsage, fmt.Errorf("%s: is not a directory", filepath.Dir(dest)))
		}
	}
	c, sid, bid, err := cp.open(ctx, label, session)
	if err != nil {
		return err
	}
	defer cp.closeBlock(c, sid, bid)
	paths := make([]string, len(srcs))
	for i, s := range srcs {
		paths[i] = s.path
	}
	args := map[string]any{"ref": "download:" + uuid.NewString(), "paths": paths}
	if cp.recursive {
		args["recursive"] = true
	}
	var began struct {
		Ticket  string `json:"ticket"`
		Roots   int64  `json:"roots"`
		Entries int64  `json:"entries"`
		Size    int64  `json:"size"`
	}
	if err := cp.method(ctx, c, sid, bid, "download_begin", args, &began); err != nil {
		return err
	}
	if !isDir && began.Roots > 1 {
		return fmt.Errorf("%s: is not a directory, and %d sources cannot share one name", dest, began.Roots)
	}
	dc, err := c.OpenBytes(ctx, began.Ticket)
	if err != nil {
		return err
	}
	defer dc.Close()
	ws := dc.WS()
	if err := ws.Write(ctx, websocket.MessageBinary, nil); err != nil { // this side sends nothing
		return err
	}
	cp.total.Store(began.Size)
	stop := make(chan struct{})
	reported := make(chan struct{})
	go func() { cp.report(stop); close(reported) }()
	plan := xfer.Plan{Dest: dest, Into: isDir, Roots: began.Roots, Entries: began.Entries, Size: began.Size}
	err = xfer.Receive(countingReader{xfer.NewFrameReader(ctx, ws), &cp.done}, plan)
	close(stop)
	<-reported
	if err != nil {
		return fmt.Errorf("nothing was changed at %s: %v", dest, err)
	}
	return nil
}
