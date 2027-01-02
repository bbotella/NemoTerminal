// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// Audio is idle until an owner explicitly opens the audio data stream.
// Neither listing the device nor restoring the tree connects to a sound
// source. All samples use the private virtual device made for this block.
type audioBlock struct {
	backend  audioProvider
	mic      bool
	mu       sync.Mutex
	closed   bool
	owner    *conn
	cancel   context.CancelFunc
	device   string
	issue    error
	failedAt time.Time
}

type audioProvider interface {
	status(st proto.AudioStatus, mic, active bool, issue error) proto.AudioStatus
	open(ctx context.Context, cancel context.CancelFunc, mic bool) (*os.File, string, func(), error)
}

func newAudioBlock(b *Block) {
	b.Creator = AudioCreator
	b.audio = &audioBlock{backend: systemAudio{}, mic: b.Flavor == MicrophoneFlavor}
}

func (a *audioBlock) protocol() string {
	if a.mic {
		return proto.MicrophonePCM
	}
	return proto.SpeakerPCM
}

func (a *audioBlock) stop(closeBlock bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = a.closed || closeBlock
	if a.cancel != nil {
		a.cancel()
	}
}

func (s *Server) audioStatus(b *Block) proto.AudioStatus {
	s.mu.Lock()
	owner := b.owner
	s.mu.Unlock()
	return b.audio.status(owner)
}

func (a *audioBlock) status(owner *conn) proto.AudioStatus {
	a.mu.Lock()
	if a.issue != nil && time.Since(a.failedAt) >= time.Second {
		a.issue = nil
	}
	backend, device, active, issue := a.backend, a.device, a.cancel != nil && owner == a.owner, a.issue
	a.mu.Unlock()
	st := proto.AudioStatus{Flavor: "speaker", Backend: "pipe_sink", Device: device}
	if a.mic {
		st.Flavor, st.Backend = "microphone", "pipe_source"
	}
	if owner != nil {
		st.Source = &proto.AudioSource{ClientID: owner.id, Streaming: active}
	}
	return backend.status(st, a.mic, active, issue)
}

func (s *Server) serveAudio(parent context.Context, ws *websocket.Conn, b *Block, tk *ticket, sub string) {
	a := b.audio
	reject := func(reason byte) {
		_ = ws.Write(parent, websocket.MessageBinary, []byte{proto.DataReject, reason})
		_ = ws.Close(websocket.StatusPolicyViolation, "audio unavailable")
	}
	if tk.dataRef != proto.DataRefAudio || sub != a.protocol() || tk.subprotocol != "" && tk.subprotocol != sub {
		reject(proto.RejectSubprotocol)
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.mu.Lock()
	sess, _ := s.session(tk.sessionID)
	if b.owner != tk.client || sess == nil || !sess.clients[tk.client] {
		s.mu.Unlock()
		reject(proto.RejectTicket)
		return
	}
	a.mu.Lock()
	s.mu.Unlock()
	if a.closed || a.cancel != nil {
		a.mu.Unlock()
		reject(proto.RejectBusy)
		return
	}
	a.cancel, a.owner, a.issue = cancel, tk.client, nil
	backend := a.backend
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.cancel, a.owner, a.device = nil, nil, ""
		a.mu.Unlock()
		s.announceAudio(b)
	}()
	f, name, cleanup, err := backend.open(ctx, cancel, a.mic)
	if err != nil {
		a.mu.Lock()
		a.issue, a.failedAt = err, time.Now()
		a.mu.Unlock()
		reject(proto.RejectBusy)
		return
	}
	cleanup = sync.OnceFunc(cleanup)
	defer cleanup()
	a.mu.Lock()
	a.device = name
	a.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { _ = f.Close() })
	defer stop()
	if !tk.writeAccept(ctx, ws) {
		return
	}
	defer ws.CloseNow()
	go s.announceAudio(b)
	if a.mic {
		ws.SetReadLimit(65536)
		for {
			kind, p, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if kind != websocket.MessageBinary || len(p)%2 != 0 {
				_ = ws.Close(websocket.StatusInvalidFramePayloadData, "expected s16le")
				return
			}
			if len(p) == 0 {
				// Drain final microphone samples before acknowledging EOF.
				cleanup()
				_ = ws.Close(websocket.StatusNormalClosure, "")
				return
			}
			if _, err := f.Write(p); err != nil {
				return
			}
		}
	}
	go func() {
		defer cancel()
		waitForSpeakerEnd(ctx, ws)
	}()
	_ = relaySpeaker(f, func(samples []byte) error {
		return ws.Write(ctx, websocket.MessageBinary, samples)
	})
}

// An empty binary message is the recorder's end marker. CloseRead
// would reject it as unexpected input, even on an entirely idle stream.
func waitForSpeakerEnd(ctx context.Context, ws *websocket.Conn) {
	kind, data, err := ws.Read(ctx)
	if err != nil {
		return
	}
	if kind != websocket.MessageBinary || len(data) != 0 {
		_ = ws.Close(websocket.StatusInvalidFramePayloadData, "expected end of speaker stream")
		return
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
}

// A virtual output can supply continuous silence even when no program is
// playing. Suppress only complete silent buffers. The partial stereo sample
// carried to the next read can be at most three bytes long.
func relaySpeaker(r io.Reader, send func([]byte) error) error {
	var buf, silence [3840]byte // up to 20 ms of 48 kHz stereo
	pending := 0
	for {
		n, err := r.Read(buf[pending:])
		n += pending
		complete := n - n%4
		if !bytes.Equal(buf[:complete], silence[:complete]) {
			if e := send(buf[:complete]); e != nil {
				return e
			}
		}
		pending = copy(buf[:], buf[complete:n])
		if err == io.EOF {
			if pending != 0 {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *Server) announceAudio(b *Block) {
	st := s.audioStatus(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if found, _ := findAnyBlock(sess, b.ID); found == b {
			s.emitBlock(sess, b, "status_changed", st)
			return
		}
	}
}

func (s *Server) audioMethod(b *Block, method string, _ json.RawMessage) (any, *proto.Error) {
	if method != "status" {
		return nil, proto.Errorf("method_not_found", "method not found: %q", method)
	}
	return s.audioStatus(b), nil
}
