// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"slices"
	"strings"
	"testing"
)

// The engine never panics, every untrusted reason is in the vocabulary, and
// the flags of a trusted command come from the launch line.
func FuzzEvaluate(f *testing.F) {
	f.Add("claude\x00--resume\x00"+u1, "claude\x00--model\x00opus\x00--\x00--print", real, home)
	f.Add("codex\x00resume\x00"+u1, "node\x00/x/codex", "/usr/bin/node", "")
	f.Add("/tmp/x/claude\x00--resume\x00"+u1, "", "", home+"/code")
	f.Add("crush\x00--session\x00"+u1, "crush\x00-c\x00run\x00--add-dir=", "/x/crush", "/")
	rs := Builtin()
	f.Fuzz(func(t *testing.T, rep, launch, prog, cwd string) {
		in := Input{Reported: split(rep), Launch: split(launch), ProgramPath: prog, Cwd: cwd, Home: home}
		for i, d := range []Decision{rs.Evaluate(in), rs.Recheck(in)} {
			if d.Trusted {
				if d.UntrustedReason != "" || len(d.Command) == 0 {
					t.Fatalf("bad trusted decision %+v", d)
				}
				// Words after the rule's command come from the launch line
				// (for Evaluate; Recheck returns the saved command).
				if r, ok := rs.Get(d.Rule); ok && r.Flags != nil && i == 0 {
					for _, a := range d.Command[len(r.Command):] {
						if !slices.Contains(in.Launch, a) {
							t.Fatalf("%q did not come from the launch line %q", a, in.Launch)
						}
					}
				}
			} else if !slices.Contains(Reasons, d.UntrustedReason) {
				t.Fatalf("reason %q", d.UntrustedReason)
			}
		}
		rs.Detect(in)
	})
}

func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x00")
}
