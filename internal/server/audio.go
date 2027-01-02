// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
	"golang.org/x/sys/unix"
)

// Audio is idle until an owner explicitly opens the audio data stream.
// Neither listing the device nor restoring the tree connects to a sound
// source. All samples use the private virtual device made for this block.
type audioBlock struct {
	mic      bool
	mu       sync.Mutex
	closed   bool
	owner    *conn
	cancel   context.CancelFunc
	device   string
	issue    string
	failedAt time.Time
}

func newAudioBlock(b *Block) {
	b.Creator = AudioCreator
	b.audio = &audioBlock{mic: b.Flavor == MicrophoneFlavor}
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
	if a.issue != "" && time.Since(a.failedAt) >= time.Second {
		a.issue = ""
	}
	device, active, issue := a.device, a.cancel != nil && owner == a.owner, a.issue
	a.mu.Unlock()
	st := proto.AudioStatus{Flavor: "speaker", Backend: "pipe_sink", Device: device}
	if a.mic {
		st.Flavor, st.Backend = "microphone", "pipe_source"
	}
	if owner != nil {
		st.Source = &proto.AudioSource{ClientID: owner.id, Streaming: active}
	}
	problem := func(code, text string) proto.AudioStatus {
		st.Problems = []proto.AudioProblem{{Code: code, Message: text}}
		return st
	}
	if runtime.GOOS == "darwin" {
		st.Backend = "coreaudio_driver"
		return problem("driver_not_installed", "Nemo has no native Core Audio driver. Use a Linux server with PulseAudio or PipeWire for audio.")
	}
	if runtime.GOOS != "linux" {
		return problem("sound_server_unavailable", "Audio streaming requires a Linux sound server.")
	}
	if _, err := exec.LookPath("pactl"); err != nil || os.Getenv("XDG_RUNTIME_DIR") == "" {
		return problem("sound_server_unavailable", "A running user sound server and pactl are required.")
	}
	if issue != "" {
		return problem("sound_server_unavailable", issue)
	}
	if device == "" {
		if _, err := pulseCommand("info"); err != nil {
			return problem("sound_server_unavailable", "The sound server did not respond.")
		}
	} else if active {
		what := "sinks"
		if a.mic {
			what = "sources"
		}
		out, _ := pulseCommand("list", "short", what)
		for _, line := range strings.Split(out, "\n") {
			cells := strings.Fields(line)
			if len(cells) >= 3 && cells[1] == device && cells[len(cells)-1] == "RUNNING" {
				st.Listening = a.mic
				st.Playing = !a.mic
				break
			}
		}
	}
	st.Ready = true
	return st
}

func pulseCommand(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pactl", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (a *audioBlock) loadDevice() (pipe *os.File, device string, cleanup func(), err error) {
	if runtime.GOOS != "linux" || os.Getenv("XDG_RUNTIME_DIR") == "" {
		return nil, "", nil, errors.New("no audio backend available")
	}
	dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "nemo-audio-")
	if err != nil {
		return nil, "", nil, err
	}
	name := filepath.Join(dir, "pcm")
	var module string
	cleanup = func() {
		if module != "" {
			_, _ = pulseCommand("unload-module", module)
		}
		if pipe != nil {
			_ = pipe.Close()
		}
		_ = os.Remove(name)
		_ = os.Remove(dir)
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if strings.ContainsAny(name, " \t\n'\"\\") {
		err = errors.New("audio runtime directory must have a simple path")
		return
	}
	kind, rate, channels := "sink", "48000", "2"
	if a.mic {
		kind, rate, channels = "source", "16000", "1"
	}
	device = "nemo_" + kind + "_" + strings.TrimPrefix(filepath.Base(dir), "nemo-audio-")
	args := []string{
		"load-module", "module-pipe-" + kind, kind + "_name=" + device, "file=" + name,
		"format=s16le", "rate=" + rate, "channels=" + channels,
	}
	raw, e := pulseCommand(args...)
	if e != nil {
		err = fmt.Errorf("cannot create virtual %s: %w", kind, e)
		return
	}
	if _, e = strconv.ParseUint(raw, 10, 32); e != nil {
		err = errors.New("unexpected sound server module id")
		return
	}
	module = raw
	// Open only the FIFO the module made in our private directory.
	info, e := os.Lstat(name)
	if e != nil || info.Mode()&os.ModeNamedPipe == 0 {
		err = errors.New("the virtual device has no PCM pipe")
		return
	}
	pipe, err = os.OpenFile(name, os.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	return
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
	a.cancel, a.owner, a.issue = cancel, tk.client, ""
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.cancel, a.owner, a.device = nil, nil, ""
		a.mu.Unlock()
		s.announceAudio(b)
	}()
	f, name, cleanup, err := a.loadDevice()
	if err != nil {
		a.mu.Lock()
		a.issue, a.failedAt = err.Error(), time.Now()
		a.mu.Unlock()
		reject(proto.RejectBusy)
		return
	}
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
