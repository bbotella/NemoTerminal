// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package difftest holds the differential-testing helpers of
// spec/validation.md: the output normaliser (§3) and the isolation guard (§1).
package difftest

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	reTypedID = regexp.MustCompile(`\b(session|window|layer|block|split|client|host|nodekey):[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reUUID    = regexp.MustCompile(`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reTime    = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})\b`)
	rePIDJSON = regexp.MustCompile(`"(pid)": ?\d+`)
	// Version lines differ by design (DEV-002).
	reVersionText = regexp.MustCompile(`(?m)^version: \S+$`)
	reVersionJSON = regexp.MustCompile(`"version": ?"[^"]*"`)
	rePIDText     = regexp.MustCompile(`(?m)^pid: \d+$`)
	reToken       = regexp.MustCompile(`"reconnect_token": "[A-Za-z0-9_-]+"`)
	reSHA256      = regexp.MustCompile(`\b[0-9a-f]{64}\b`)
	reCommit      = regexp.MustCompile(`\b[0-9a-f]{40}\b`)
	// A short ID must hold a digit, so words such as "facade" survive.
	reShortID  = regexp.MustCompile(`\b[0-9a-f]{6}\b`)
	reWinLabel = regexp.MustCompile(`\bWindow [0-9a-f]{8}\b`)
)

// Normalizer rewrites volatile values so that two runs, or two
// implementations, can be compared (validation.md §3). IDs become <kind:N>
// numbered by first appearance across everything one Normalizer sees, so
// identity relations between outputs are still checked.
type Normalizer struct {
	ids   map[string]string
	count map[string]int
	// Replace maps literal strings (temporary directories, the user name,
	// version strings) to placeholders. Longest keys are replaced first.
	Replace map[string]string
}

// New returns an empty Normalizer.
func New() *Normalizer {
	return &Normalizer{ids: map[string]string{}, count: map[string]int{}, Replace: map[string]string{}}
}

func (n *Normalizer) name(kind, id string) string {
	if p, ok := n.ids[id]; ok {
		return p
	}
	n.count[kind]++
	p := fmt.Sprintf("<%s:%d>", kind, n.count[kind])
	n.ids[id] = p
	return p
}

// Normalize returns s with volatile values replaced.
func (n *Normalizer) Normalize(s string) string {
	keys := make([]string, 0, len(n.Replace))
	for k := range n.Replace {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		s = strings.ReplaceAll(s, k, n.Replace[k])
	}
	s = reTypedID.ReplaceAllStringFunc(s, func(id string) string {
		kind, _, _ := strings.Cut(id, ":")
		return n.name(kind, id)
	})
	s = reUUID.ReplaceAllStringFunc(s, func(id string) string { return n.name("uuid", id) })
	s = reTime.ReplaceAllString(s, "<time>")
	s = rePIDJSON.ReplaceAllString(s, `"$1":<pid>`)
	s = rePIDText.ReplaceAllString(s, "pid: <pid>")
	s = reVersionText.ReplaceAllString(s, "version: <version>")
	s = reVersionJSON.ReplaceAllString(s, `"version": "<version>"`)
	s = reToken.ReplaceAllString(s, `"reconnect_token": "<token>"`)
	s = reSHA256.ReplaceAllString(s, "<sha256>")
	s = reCommit.ReplaceAllString(s, "<commit>")
	// Table output: default window labels and short IDs (the last 6 hex
	// digits). Placeholders keep the width so column alignment still compares.
	s = reWinLabel.ReplaceAllString(s, "Window ########")
	s = reShortID.ReplaceAllStringFunc(s, func(h string) string {
		if strings.ContainsAny(h, "0123456789") {
			return "######"
		}
		return h
	})
	s = maskIDColumn(s)
	return s
}

// maskIDColumn masks the values under an "ID" table header. An ID tail can
// be letters only ("ccabeb"), which the digit rule above leaves alone so
// that words survive; in the ID column it is still an ID.
func maskIDColumn(s string) string {
	lines := strings.Split(s, "\n")
	col := -1
	for i, l := range lines {
		if l == "" {
			col = -1
			continue
		}
		if j := idHeader.FindStringIndex(l); j != nil {
			col = j[0]
			if l[j[0]] == ' ' {
				col++
			}
			continue
		}
		if col >= 0 && col+6 <= len(l) && reShortID.MatchString(l[col:col+6]) &&
			(col+6 == len(l) || l[col+6] == ' ') && (col == 0 || l[col-1] == ' ') {
			lines[i] = l[:col] + "######" + l[col+6:]
		}
	}
	return strings.Join(lines, "\n")
}

var idHeader = regexp.MustCompile(`(^| )ID( |$)`)
