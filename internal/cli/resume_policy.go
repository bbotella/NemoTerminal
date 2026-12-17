// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"path/filepath"
	"sync/atomic"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/internal/resume/rules"
	"github.com/bbotella/NemoTerminal/internal/server"
)

// rulesPolicy adapts the trust-rule engine to the server's ResumePolicy
// (010 T6). Its rules come from init.lua (010 T7): the server hands it the
// settings of each load that ran to its end. Before the first one it
// trusts nothing (RESUME-RULE-031).
type rulesPolicy struct{ cur atomic.Pointer[rules.Rules] }

func newRulesPolicy() *rulesPolicy {
	p := &rulesPolicy{}
	p.cur.Store(rules.Incomplete())
	return p
}

// resumeSettings turns the config's rex.set calls into the engine's input.
func resumeSettings(ss []nlua.Setting) []rules.Setting {
	out := make([]rules.Setting, len(ss))
	for i, s := range ss {
		out[i] = rules.Setting{Key: s.Key, Value: s.Value, Source: s.Source}
	}
	return out
}

// settingWarnings turns the engine's warnings into config diagnostics.
func settingWarnings(ws []rules.Warning) []nlua.Diagnostic {
	out := make([]nlua.Diagnostic, len(ws))
	for i, w := range ws {
		out[i] = nlua.Diagnostic{Severity: "warning", Source: w.Source, Message: w.Message}
	}
	return out
}

// Ready reports whether a config load has set the rules
// (server.ResumeReadiness).
func (p *rulesPolicy) Ready() bool { return p.cur.Load().Ready() }

// ApplySettings swaps in the rules built from settings
// (server.ConfiguredResumePolicy).
func (p *rulesPolicy) ApplySettings(ss []nlua.Setting) []nlua.Diagnostic {
	a := rules.Apply(resumeSettings(ss))
	p.cur.Store(a.Rules)
	return settingWarnings(a.Warnings)
}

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

func (p *rulesPolicy) Evaluate(in server.ResumeInput) server.ResumeDecision {
	return fromDecision(p.cur.Load().Evaluate(toInput(in)))
}

func (p *rulesPolicy) Recheck(in server.ResumeInput) server.ResumeDecision {
	return fromDecision(p.cur.Load().Recheck(toInput(in)))
}

func (p *rulesPolicy) Detect(in server.ResumeInput) (server.ResumeDecision, bool) {
	d, ok := p.cur.Load().Detect(toInput(in))
	return fromDecision(d), ok
}
