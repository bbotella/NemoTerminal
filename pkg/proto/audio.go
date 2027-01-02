// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package proto

// AudioStatus is shared by the block's status response and status_changed.
type AudioStatus struct {
	Flavor    string         `json:"flavor"`
	Ready     bool           `json:"ready"`
	Backend   string         `json:"backend"`
	Device    string         `json:"device,omitempty"`
	Listening bool           `json:"listening"`
	Playing   bool           `json:"playing,omitempty"`
	Source    *AudioSource   `json:"source,omitempty"`
	Problems  []AudioProblem `json:"problems,omitempty"`
}

type AudioSource struct {
	ClientID  string `json:"client_id"`
	Streaming bool   `json:"streaming"`
}

type AudioProblem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
