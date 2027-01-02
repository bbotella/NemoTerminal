// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package cli

import (
	"context"
	"errors"
)

var errMacAudio = errors.New("microphone access and driver installation are available only on the server Mac")

func audioAccess(context.Context) (bool, error)                        { return false, errMacAudio }
func audioInstall(context.Context, string, bool, bool) (string, error) { return "", errMacAudio }
