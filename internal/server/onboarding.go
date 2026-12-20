// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Onboarding blocks (ONBOARD-*): a walkthrough's place, kept by the server
// and drawn by a graphical client. The server holds only the step it is on.

const (
	OnboardingCreator = "com.superlogical.onboarding"
	OnboardingFlavor  = OnboardingCreator + ".onboarding"
)

// onboardingBlock is the walkthrough's state. Guarded by the server's mu.
type onboardingBlock struct {
	step string // empty: the first step
	gen  int64  // goes up with every change
}

// newOnboarding makes one from its options: a step to start on. Fields it
// does not know are ignored (ONBOARD-BLOCK-001).
func newOnboarding(raw json.RawMessage) (*onboardingBlock, error) {
	type Options struct {
		Step string `json:"step"`
	}
	var opts Options
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return nil, fmt.Errorf("decoding flavor options: %v", err)
		}
	}
	return &onboardingBlock{step: opts.Step}, nil
}

// state is the reply of both methods and the step_changed payload: no step
// means the first (ONBOARD-METHOD-001).
func (ob *onboardingBlock) state() obj {
	if ob.step == "" {
		return o("generation", ob.gen)
	}
	return o("generation", ob.gen, "step", ob.step)
}

// onboardingMethod answers block.method on an onboarding block
// (ONBOARD-METHOD-001, ONBOARD-METHOD-002).
func (s *Server) onboardingMethod(sess *Session, b *Block, method string, args json.RawMessage) (any, *proto.Error) {
	switch method {
	case "state":
		s.mu.Lock()
		defer s.mu.Unlock()
		return b.ob.state(), nil
	case "set_step":
		var fields map[string]json.RawMessage
		if len(args) > 0 {
			if err := json.Unmarshal(args, &fields); err != nil {
				return nil, proto.Errorf("bad_request", "decoding input: %v", err)
			}
		}
		if _, ok := fields["step"]; !ok {
			return nil, proto.Errorf("bad_request", "validating input: validating root: required: missing properties: [%q]", "step")
		}
		type SetStepReq struct {
			Step string `json:"step"`
		}
		var req SetStepReq
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, proto.Errorf("bad_request", "decoding input: %v", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if req.Step != b.ob.step {
			b.ob.step = req.Step
			b.ob.gen++
			s.emitBlock(sess, b, "step_changed", b.ob.state())
			s.requestSave()
		}
		return b.ob.state(), nil
	}
	return nil, proto.Errorf("method_not_found", "method not found: %q", method)
}
