// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package server

import (
	"context"
	"errors"
	"os"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type systemAudio struct{}

func (systemAudio) status(st proto.AudioStatus, _, _ bool, _ error) proto.AudioStatus {
	st.Problems = []proto.AudioProblem{{Code: "sound_server_unavailable", Message: "Audio streaming requires Core Audio on macOS or a Linux sound server."}}
	return st
}

func (systemAudio) open(context.Context, context.CancelFunc, bool) (*os.File, string, func(), error) {
	return nil, "", nil, errors.New("no audio backend available")
}
