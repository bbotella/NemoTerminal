// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// covers: TREE-DROP-001
func TestBrowserDropArchive(t *testing.T) {
	t.Run("local", func(t *testing.T) { browserDropArchive(t, false) })
	t.Run("remote", func(t *testing.T) { browserDropArchive(t, true) })
}

// covers: TREE-HOSTFILES-001
func browserDropArchive(t *testing.T, remote bool) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	dir := t.TempDir()
	cr := c.createSession("stream", cmdBlock("/bin/cat"))
	var id struct {
		ID string `json:"block_id"`
	}
	req := o("session_id", cr.SessionID, "flavor", BrowserFlavor, "options", o("working_dir", dir))
	if remote {
		far := startServer(t, nil)
		req = append(req, kv{"host", registerPeer(t, c, far.ep.String())})
	}
	c.call("session.new_block", req, &id)
	if remote {
		// A transfer can originate in a different attached client. It
		// should not need to take the terminal from its owner.
		c = dial(t, ts)
		c.attach(cr.SessionID)
	}
	call := func(m string, args obj, v any) {
		t.Helper()
		c.call("block.method", o("session_id", cr.SessionID, "block_id", id.ID, "method", m, "args", args), v)
	}
	var drop struct{ Send []struct{ Ref string } }
	call("drop", o("items", []obj{o("kind", "file", "name", "a.txt", "mime", "text/plain", "size", 5)}), &drop)
	if len(drop.Send) != 1 {
		t.Fatal(drop)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if e := tw.WriteHeader(&tar.Header{Name: "from.txt", Size: 5, Mode: 0600}); e != nil {
		t.Fatal(e)
	}
	_, _ = io.WriteString(tw, "hello")
	_ = tw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	stream, e := c.OpenData(ctx, cr.SessionID, id.ID, drop.Send[0].Ref, proto.DataBytes)
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Close()
	for _, data := range [][]byte{buf.Bytes(), nil} {
		if e := stream.WS().Write(ctx, websocket.MessageBinary, data); e != nil {
			t.Fatal(e)
		}
	}
	for {
		_, e := stream.ReadRaw(ctx)
		if e != nil {
			if websocket.CloseStatus(e) != websocket.StatusNormalClosure {
				t.Fatal(e)
			}
			break
		}
	}
	if data, e := os.ReadFile(filepath.Join(dir, "a.txt")); e != nil || string(data) != "hello" {
		t.Fatal(e, string(data))
	}
	var drag struct{ Items []struct{ Ref string } }
	call("drag", o("at", o("x", 3, "y", 1)), &drag)
	if len(drag.Items) != 1 {
		t.Fatal(drag)
	}
	stream, e = c.OpenData(ctx, cr.SessionID, id.ID, drag.Items[0].Ref, proto.DataBytes)
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Close()
	_ = stream.WS().Write(ctx, websocket.MessageBinary, nil)
	buf.Reset()
	for {
		data, e := stream.ReadRaw(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if len(data) == 0 {
			break
		}
		buf.Write(data)
	}
	tr := tar.NewReader(&buf)
	h, e := tr.Next()
	if e != nil || h.Name != "a.txt" {
		t.Fatal(h, e)
	}
	if data, e := io.ReadAll(tr); e != nil || string(data) != "hello" {
		t.Fatal(string(data), e)
	}
}

// covers: TREE-HOSTFILES-001
func TestRemoteFileTicket(t *testing.T) {
	far, near := startServer(t, nil), startServer(t, nil)
	c := dial(t, near)
	sid := c.createSession("copy", nil).SessionID
	host := registerPeer(t, c, far.ep.String())
	dir := t.TempDir()
	const content = "temporary data for remote transfer\n"
	source := filepath.Join(dir, "origin.txt")
	if err := os.WriteFile(source, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for _, flavor := range []string{TerminalShellFlavor, BrowserFlavor} {
		var created struct {
			ID string `json:"block_id"`
		}
		options := o("working_dir", dir)
		if flavor == TerminalShellFlavor {
			options = o("command", []string{"/bin/cat"}, "shell", "none")
		}
		c.call("session.new_block", o("session_id", sid, "flavor", flavor, "host", host, "options", options), &created)
		connect := func(name string, args obj) *websocket.Conn {
			t.Helper()
			var begin struct{ Ticket string }
			c.call("block.method", o("session_id", sid, "block_id", created.ID, "method", name, "args", args), &begin)
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			stream, e := c.OpenBytes(ctx, begin.Ticket)
			if e != nil {
				t.Fatalf("%s %s: %v", flavor, name, e)
			}
			if second, e := c.OpenBytes(ctx, begin.Ticket); e == nil {
				second.Close()
				t.Fatal("ticket accepted twice")
			}
			t.Cleanup(func() { stream.WS().CloseNow() })
			return stream.WS()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		args := o("ref", proto.NewID("download"))
		if flavor == BrowserFlavor {
			args = append(args, kv{"paths", []string{"origin.txt"}})
		} else {
			args = append(args, kv{"path", source})
		}
		ws := connect("download_begin", args)
		if err := ws.Write(ctx, websocket.MessageBinary, nil); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		for {
			_, frame, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(frame) == 0 {
				break
			}
			buf.Write(frame)
		}
		if flavor == TerminalShellFlavor {
			if buf.String() != content {
				t.Errorf("raw bytes %q", buf.Bytes())
			}
			continue
		}
		tr := tar.NewReader(bytes.NewReader(buf.Bytes()))
		h, e := tr.Next()
		if e != nil || h.Name != "origin.txt" {
			t.Fatal(h, e)
		}
		body, e := io.ReadAll(tr)
		if e != nil || string(body) != content {
			t.Fatal(string(body), e)
		}
		to := connect("upload_begin", o("ref", proto.NewID("upload"), "path", "copy.txt", "roots", 1, "size", len(content), "entries", 1))
		for _, data := range [][]byte{buf.Bytes(), nil} {
			if e := to.Write(ctx, websocket.MessageBinary, data); e != nil {
				t.Fatal(e)
			}
		}
		for {
			_, _, e := to.Read(ctx)
			if e != nil {
				if websocket.CloseStatus(e) != websocket.StatusNormalClosure {
					t.Fatal(e)
				}
				break
			}
		}
		if got, e := os.ReadFile(filepath.Join(dir, "copy.txt")); e != nil || string(got) != content {
			t.Fatal(e, string(got))
		}
	}
}
