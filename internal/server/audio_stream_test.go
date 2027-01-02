// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

type testAudio struct {
	peer     chan *os.File
	released chan bool
}

func (p testAudio) status(st proto.AudioStatus, mic, active bool, issue error) proto.AudioStatus {
	st.Ready = p.peer != nil
	if !st.Ready {
		st.Problems = []proto.AudioProblem{{Code: "driver_not_installed", Message: "test driver missing"}}
	}
	return st
}
func (p testAudio) open(_ context.Context, _ context.CancelFunc, mic bool) (*os.File, string, func(), error) {
	if p.peer == nil {
		return nil, "", nil, errors.New("missing driver")
	}
	r, w, e := os.Pipe()
	if e != nil {
		return nil, "", nil, e
	}
	self, peer := r, w
	if mic {
		self, peer = w, r
	}
	p.peer <- peer
	return self, "test", func() { self.Close(); p.released <- true }, nil
}

func useAudio(t *testing.T, ts *testServer, sid, bid string, provider audioProvider) {
	t.Helper()
	ts.srv.mu.Lock()
	defer ts.srv.mu.Unlock()
	sess, e := ts.srv.session(sid)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := findAnyBlock(sess, bid)
	if b == nil || b.audio == nil {
		t.Fatal("missing audio block")
	}
	b.audio.mu.Lock()
	b.audio.backend = provider
	b.audio.mu.Unlock()
}

// covers: MEDIA-HAL-002, MEDIA-BLOCK-001
func TestAudioVirtualRoutes(t *testing.T) {
	for _, mic := range []bool{true, false} {
		flavor, wire := SpeakerFlavor, proto.SpeakerPCM
		if mic {
			flavor, wire = MicrophoneFlavor, proto.MicrophonePCM
		}
		t.Run(flavor, func(t *testing.T) {
			ts := startServer(t, nil)
			a, b := dial(t, ts), dial(t, ts)
			sid := a.createSession("stream", nil).SessionID
			b.attach(sid)
			var created struct {
				ID string `json:"block_id"`
			}
			a.call("session.new_block", o("session_id", sid, "flavor", flavor), &created)
			bid := created.ID
			provider := testAudio{make(chan *os.File, 2), make(chan bool, 2)}
			useAudio(t, ts, sid, bid, provider)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			first, e := a.OpenData(ctx, sid, bid, proto.DataRefAudio, wire)
			if e != nil {
				t.Fatal(e)
			}
			defer first.Close()
			peer := <-provider.peer
			defer peer.Close()
			if other, e := a.OpenData(ctx, sid, bid, proto.DataRefAudio, wire); e == nil {
				other.Close()
				t.Fatal("second stream admitted")
			}
			var st proto.AudioStatus
			a.call("block.method", o("session_id", sid, "block_id", bid, "method", "status"), &st)
			if !st.Ready || st.Device != "test" || st.Source == nil || !st.Source.Streaming {
				t.Fatal("missing streaming owner", st)
			}
			data := []byte{0, 127, 254, 0, 50, 175, 0, 0}
			if mic {
				_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
				if e := first.WS().Write(ctx, websocket.MessageBinary, data); e != nil {
					t.Fatal(e)
				}
				got := make([]byte, len(data))
				if _, e := io.ReadFull(peer, got); e != nil || !bytes.Equal(got, data) {
					t.Fatal("microphone", e)
				}
			} else {
				if _, e := peer.Write(data); e != nil {
					t.Fatal(e)
				}
				if got, e := first.ReadRaw(ctx); e != nil || !bytes.Equal(got, data) {
					t.Fatal("speaker", e)
				}
			}
			b.call("session.own_block", o("session_id", sid, "block_ids", []string{bid}, "mode", "take"), nil)
			select {
			case <-provider.released:
			case <-time.After(2 * time.Second):
				t.Fatal("old owner's route remained open")
			}
			if _, e := first.ReadRaw(ctx); e == nil {
				t.Fatal("old stream survived transfer")
			}
			for {
				b.call("block.method", o("session_id", sid, "block_id", bid, "method", "status"), &st)
				if st.Source != nil && !st.Source.Streaming {
					break
				}
				if ctx.Err() != nil {
					t.Fatal("ownership handoff")
				}
				time.Sleep(time.Millisecond)
			}
			second, e := b.OpenData(ctx, sid, bid, proto.DataRefAudio, wire)
			if e != nil {
				t.Fatal("new owner", e)
			}
			defer second.Close()
			next := <-provider.peer
			defer next.Close()
			b.Close()
			select {
			case <-provider.released:
			case <-time.After(2 * time.Second):
				t.Fatal("connection close kept route open")
			}
		})
	}
}
