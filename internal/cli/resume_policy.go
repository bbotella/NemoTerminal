// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"path/filepath"

	"github.com/bbotella/NemoTerminal/internal/resume/rules"
	"github.com/bbotella/NemoTerminal/internal/server"
)

// rulesPolicy adapts the trust-rule engine to the server's ResumePolicy
// (010 T6).
type rulesPolicy struct{ r *rules.Rules }

func toInput(in server.ResumeInput) rules.Input {
	return rules.Input{Reported: in.Reported, Launch: in.Launch, ProgramPath: in.ProgramPath, Cwd: in.Cwd,
		Home: in.Home, Wrapped: in.Wrapped, Resolve: resolvePath}
}

func fromDecision(d rules.Decision) server.ResumeDecision {
	return server.ResumeDecision{Trusted: d.Trusted, Rule: d.Rule, Command: d.Command,
		ReportedCommand: d.ReportedCommand, UntrustedReason: d.UntrustedReason}
}

func resolvePath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func (p rulesPolicy) Evaluate(in server.ResumeInput) server.ResumeDecision {
	return fromDecision(p.r.Evaluate(toInput(in)))
}

func (p rulesPolicy) Recheck(in server.ResumeInput) server.ResumeDecision {
	return fromDecision(p.r.Recheck(toInput(in)))
}

func (p rulesPolicy) Detect(in server.ResumeInput) (server.ResumeDecision, bool) {
	d, ok := p.r.Detect(toInput(in))
	return fromDecision(d), ok
}
