// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"path/filepath"
	"strings"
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
	out := make([]rules.Setting, 0, len(ss))
	for _, s := range ss {
		// Only the resume settings concern the rules; the others
		// (terminal.*, CFG-SET-003) are read by the server.
		if s.Key == "resume.defaults" || s.Key == "resume.trust" || strings.HasPrefix(s.Key, "resume.trust.") {
			out = append(out, rules.Setting{Key: s.Key, Value: s.Value, Source: s.Source})
		}
	}
	return out
}

// otherSettings returns the settings that are not resume settings, the
// last value of each key (CFG-SET-003), in the order of their first line.
func otherSettings(ss []nlua.Setting) []rules.SettingReport {
	var out []rules.SettingReport
	at := map[string]int{}
	for _, s := range ss {
		if strings.HasPrefix(s.Key, "resume.") {
			continue
		}
		r := rules.SettingReport{Key: s.Key, Value: s.Value, Source: s.Source}
		if i, ok := at[s.Key]; ok {
			out[i] = r
			continue
		}
		at[s.Key] = len(out)
		out = append(out, r)
	}
	return out
}

// checkResumeSetting refuses a rex.set that would reach below a value
// that is not a table (CFG-SET-002); it is nlua.LoadOptions.CheckSetting.
func checkResumeSetting(prior []nlua.Setting, key string) string {
	if at, what := rules.Blocked(resumeSettings(prior), key); at != "" {
		return fmt.Sprintf("%q cannot be set, since %q holds %s rather than a table", key, at, what)
	}
	return ""
}

// CheckSetting lets the server's config loads refuse the same settings as
// config check (server.ResumeSettingChecker).
func (p *rulesPolicy) CheckSetting(prior []nlua.Setting, key string) string {
	return checkResumeSetting(prior, key)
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
	r := p.cur.Load()
	return liveDecision(r, in, r.Evaluate(toInput(in)))
}

func (p *rulesPolicy) Recheck(in server.ResumeInput) server.ResumeDecision {
	return fromDecision(p.cur.Load().Recheck(toInput(in)))
}

func (p *rulesPolicy) Detect(in server.ResumeInput) (server.ResumeDecision, bool) {
	r := p.cur.Load()
	d, ok := r.Detect(toInput(in))
	return liveDecision(r, in, d), ok
}

func liveDecision(r *rules.Rules, in server.ResumeInput, d rules.Decision) server.ResumeDecision {
	out := fromDecision(d)
	if d.Trusted && in.SearchPath != nil {
		out.RestartPath, out.UntrustedReason = r.RestartFile(toInput(in), d, in.SearchPath)
		out.Trusted = out.RestartPath != ""
	}
	return out
}
