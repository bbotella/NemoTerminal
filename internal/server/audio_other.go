// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package server

import (
	"errors"
	"os"
)

func (a *audioBlock) loadDevice() (*os.File, string, func(), error) {
	return nil, "", nil, errors.New("no audio backend available")
}
