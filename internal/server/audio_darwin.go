// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"os"

	"github.com/bbotella/NemoTerminal/internal/coreaudio"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type systemAudio struct{}

func audioName(mic bool) string {
	if mic {
		return "Nemo Microphone"
	}
	return "Nemo Speaker"
}

func (systemAudio) status(st proto.AudioStatus, mic, _ bool, issue error) proto.AudioStatus {
	st.Backend = "coreaudio_driver"
	var busy bool
	if issue == nil {
		busy, issue = coreaudio.Probe(mic)
	}
	if issue != nil {
		p := coreaudio.Problem{Code: "sound_server_unavailable", Text: "The virtual device is unavailable."}
		_ = errors.As(issue, &p)
		st.Problems = []proto.AudioProblem{{Code: p.Code, Message: p.Text}}
		return st
	}
	st.Ready = true
	st.Device = audioName(mic)
	st.Listening = mic && busy
	st.Playing = !mic && busy
	return st
}

func (systemAudio) open(ctx context.Context, cancel context.CancelFunc, mic bool) (*os.File, string, func(), error) {
	f, cleanup, err := coreaudio.Open(ctx, cancel, mic)
	return f, audioName(mic), cleanup, err
}
