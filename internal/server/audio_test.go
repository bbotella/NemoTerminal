// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: MEDIA-BLOCK-001
func TestAudioStatusAndOwnership(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no driver, no real devices
	ts := startServer(t, nil)
	a := dial(t, ts)
	b := dial(t, ts)
	sid := a.createSession("audio", nil).SessionID
	b.attach(sid)
	for _, v := range []struct{ flavor, role, wire string }{{MicrophoneFlavor, "microphone", proto.MicrophonePCM}, {SpeakerFlavor, "speaker", proto.SpeakerPCM}} {
		var cr struct {
			ID string `json:"block_id"`
		}
		a.call("session.new_block", o("session_id", sid, "flavor", v.flavor), &cr)
		useAudio(t, ts, sid, cr.ID, testAudio{})
		var st proto.AudioStatus
		a.call("block.method", o("session_id", sid, "block_id", cr.ID, "method", "status"), &st)
		if st.Ready || st.Flavor != v.role || st.Backend == "" || len(st.Problems) == 0 || st.Source == nil || st.Source.Streaming {
			t.Fatalf("status: %+v", st)
		}
		p := o("session_id", sid, "block_id", cr.ID, "data_ref_id", proto.DataRefAudio, "subprotocol", v.wire)
		if e := b.callErr("data.connect", p); e.Code != "refused" {
			t.Fatalf("non-owner: %v", e)
		}
		a.call("block.close", o("session_id", sid, "block_id", cr.ID), nil)
	}
}
