// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// DataConn is an open data connection to one block (DATA-HS-001).
type DataConn struct {
	ws     *websocket.Conn
	Accept proto.Accept
}

// OpenTerminal asks for a ticket on c (which must be attached to the
// session) and opens a nemo.data.terminal.v1 connection with it.
func (c *Conn) OpenTerminal(ctx context.Context, sessionID, blockID string) (*DataConn, error) {
	return c.openTerminal(ctx, sessionID, blockID, proto.DataTerminalNemo)
}

// OpenRexTerminal opens a rex.data.terminal.v1 connection, the one Rex
// servers offer (DATA-TERM-001): its first message is a native snapshot,
// and the program's input and size go through block.method.
func (c *Conn) OpenRexTerminal(ctx context.Context, sessionID, blockID string) (*DataConn, error) {
	return c.openTerminal(ctx, sessionID, blockID, proto.DataTerminalRex)
}

func (c *Conn) openTerminal(ctx context.Context, sessionID, blockID, sub string) (*DataConn, error) {
	return c.OpenData(ctx, sessionID, blockID, proto.DataRefTerminal, sub)
}

// OpenData connects a server-provided data reference over this control
// connection's transport, including an already established SSH forward.
func (c *Conn) OpenData(ctx context.Context, sessionID, blockID, ref, sub string) (*DataConn, error) {
	var tk struct{ Ticket string }
	if err := c.Call(ctx, "data.connect", map[string]string{"session_id": sessionID, "block_id": blockID, "data_ref_id": ref, "subprotocol": sub}, &tk); err != nil {
		return nil, err
	}
	return c.OpenTicket(ctx, tk.Ticket, sub)
}

// OpenTicket uses a grant on the transport that issued it, including
// the same local forward when the remote endpoint is reached over SSH.
func (c *Conn) OpenTicket(ctx context.Context, ticket, sub string) (*DataConn, error) {
	return DialData(ctx, c.endpoint, ticket, sub)
}

// DialData opens /api/data and performs the ticket handshake.
func DialData(ctx context.Context, ep Endpoint, ticket, subprotocol string) (*DataConn, error) {
	raw, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil || len(raw) != proto.TicketBytes {
		return nil, fmt.Errorf("malformed ticket")
	}
	ws, err := dialWS(ctx, ep, proto.DataPath, subprotocol)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(proto.MaxMessageBytes * 16)
	if err := ws.Write(ctx, websocket.MessageBinary, append([]byte{proto.DataHello}, raw...)); err != nil {
		ws.CloseNow()
		return nil, err
	}
	_, b, err := ws.Read(ctx)
	if err != nil {
		ws.CloseNow()
		return nil, err
	}
	acc, err := proto.ParseAccept(b)
	if err != nil {
		ws.CloseNow()
		return nil, err
	}
	return &DataConn{ws: ws, Accept: acc}, nil
}

// Frame is one server frame of nemo.data.terminal.v1.
type Frame struct {
	Kind       byte
	Cols, Rows int    // SNAPSHOT
	Data       []byte // SNAPSHOT bytes or OUTPUT bytes
	ExitCode   int    // EXIT
}

// Read returns the next frame.
func (d *DataConn) Read(ctx context.Context) (Frame, error) {
	_, b, err := d.ws.Read(ctx)
	if err != nil {
		return Frame{}, err
	}
	if len(b) == 0 {
		return Frame{}, fmt.Errorf("empty data frame")
	}
	f := Frame{Kind: b[0]}
	switch b[0] {
	case proto.FrameSnapshot:
		f.Cols, f.Rows, f.Data, err = proto.ParseSize(b)
	case proto.FrameOutput:
		f.Data = b[1:]
	case proto.FrameExit:
		if len(b) < 5 {
			return f, fmt.Errorf("short exit frame")
		}
		f.ExitCode = int(int32(binary.LittleEndian.Uint32(b[1:5])))
	}
	return f, err
}

// ReadRaw returns the next message as it arrived, for subprotocols whose
// messages are not nemo.data.terminal.v1 frames (rex.data.terminal.v1).
func (d *DataConn) ReadRaw(ctx context.Context) ([]byte, error) {
	_, b, err := d.ws.Read(ctx)
	return b, err
}

// Input sends bytes to the program.
func (d *DataConn) Input(ctx context.Context, p []byte) error {
	return d.ws.Write(ctx, websocket.MessageBinary, append([]byte{proto.FrameInput}, p...))
}

// Resize sets the block's size.
func (d *DataConn) Resize(ctx context.Context, cols, rows int) error {
	return d.ws.Write(ctx, websocket.MessageBinary, proto.SizeFrame(proto.FrameResize, cols, rows, nil))
}

// Close ends the data connection; the block keeps running (ARCH-ATTACH-001).
func (d *DataConn) Close() error { return d.ws.Close(websocket.StatusNormalClosure, "") }

// OpenBytes opens the rex.data.bytes.v1 connection a ticket from an fs
// block's upload_begin or download_begin grants (FS-DATA-001).
func (c *Conn) OpenBytes(ctx context.Context, ticket string) (*DataConn, error) {
	return c.OpenTicket(ctx, ticket, proto.DataBytes)
}

// WS is the connection's WebSocket, for subprotocols that frame their own
// messages.
func (d *DataConn) WS() *websocket.Conn { return d.ws }

// CloseCode is the status a WebSocket close carried, or -1.
func CloseCode(err error) int { return int(websocket.CloseStatus(err)) }
