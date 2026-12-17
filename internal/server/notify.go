// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strconv"
	"strings"
)

// notifyEvent maps an OSC 9 or OSC 777 body to the block event it raises
// (TERM-NOTIFY-001, TERM-PROGRESS-001), as observed on the reference:
//
//	9;4;STATE[;N]     progress_report {state[, progress]}
//	9;TEXT            desktop_notification {title: "", body: TEXT}
//	777;notify;T;B    desktop_notification {title: T, body: B}
//
// A 9;4 body with an unknown or missing state is an ordinary notification.
func notifyEvent(body string) (name string, payload obj, ok bool) {
	if rest, found := strings.CutPrefix(body, "777;notify;"); found {
		title, text, two := strings.Cut(rest, ";")
		if !two {
			return "", nil, false
		}
		return "desktop_notification", o("title", title, "body", text), true
	}
	text, found := strings.CutPrefix(body, "9;")
	if !found {
		return "", nil, false
	}
	if p, ok := progress(text); ok {
		return "progress_report", p, true
	}
	return "desktop_notification", o("title", "", "body", text), true
}

// progress parses "4;STATE[;N]".
func progress(text string) (obj, bool) {
	rest, found := strings.CutPrefix(text, "4;")
	if !found {
		return nil, false
	}
	stateStr, value, hasValue := strings.Cut(rest, ";")
	states := map[string]string{"0": "remove", "1": "set", "2": "error", "3": "indeterminate", "4": "pause"}
	state, known := states[stateStr]
	if !known {
		return nil, false
	}
	p := o("state", state)
	n, err := strconv.Atoi(value)
	switch {
	case state == "remove" || state == "indeterminate":
	case hasValue && err == nil:
		p = append(p, kv{"progress", min(max(n, 0), 100)})
	case state == "set" && (!hasValue || value == ""):
		p = append(p, kv{"progress", 0}) // a bare "set" means 0%
	}
	return p, true
}
