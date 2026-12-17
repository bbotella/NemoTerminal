// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package skillguide holds the guide that nemo's agent skill prints
// (spec/features/016-agent-skill, CLI-SKILL-014). The text is nemo's own.
package skillguide

import (
	_ "embed"
	"strings"
)

//go:embed guide.md
var guide string

const placeholder = "{{SESSION_NAMING}}"

const namingOn = `
## Naming the session

As soon as the user's first real request makes the task clear, give your session a short label that
names it, such as ` + "`nemo session rename SESSION fix-login-redirect`" + `: two to four lowercase words
joined by hyphens. Keep a label that already describes the task, replace generic ones, and rename again
when the task changes. If the user asks for a particular label, use theirs. A failed rename should not
stop the task.
`

const namingOff = `
## Naming the session

Rename your session only when the user asks: ` + "`nemo session rename SESSION LABEL`" + `.
`

// Guide returns the guide. With sessionNaming the agent is told to label its
// session after its task without being asked.
func Guide(sessionNaming bool) string {
	part := namingOff
	if sessionNaming {
		part = namingOn
	}
	return strings.Replace(guide, placeholder, part, 1)
}
