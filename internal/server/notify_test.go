// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The cases are the reference's observed answers.
// covers: TERM-NOTIFY-001, TERM-PROGRESS-001
func TestNotifyEvent(t *testing.T) {
	for body, want := range map[string]string{
		"9;4;1;40":              `progress_report {"state":"set","progress":40}`,
		"9;4;1":                 `progress_report {"state":"set","progress":0}`,
		"9;4;1;150":             `progress_report {"state":"set","progress":100}`,
		"9;4;1;abc":             `progress_report {"state":"set"}`,
		"9;4;2":                 `progress_report {"state":"error"}`,
		"9;4;2;101":             `progress_report {"state":"error","progress":100}`,
		"9;4;3":                 `progress_report {"state":"indeterminate"}`,
		"9;4;3;":                `progress_report {"state":"indeterminate"}`,
		"9;4;4;30":              `progress_report {"state":"pause","progress":30}`,
		"9;4;0;55":              `progress_report {"state":"remove"}`,
		"9;4;5;20":              `desktop_notification {"title":"","body":"4;5;20"}`,
		"9;4":                   `desktop_notification {"title":"","body":"4"}`,
		"9;":                    `desktop_notification {"title":"","body":""}`,
		"9;hello notify":        `desktop_notification {"title":"","body":"hello notify"}`,
		"777;notify;Title;Body": `desktop_notification {"title":"Title","body":"Body"}`,
		"777;notify;T;a;b":      `desktop_notification {"title":"T","body":"a;b"}`,
		"777;notify;OnlyTitle":  ``,
		"99;;hi":                ``,
		"7777;notify;x;y":       ``,
	} {
		name, p, ok := notifyEvent(body)
		got := ""
		if ok {
			b, _ := json.Marshal(p)
			got = name + " " + string(b)
		}
		if got != want {
			t.Errorf("%q: got %s, want %s", body, got, want)
		}
	}
}

// covers: TERM-PROGRESS-001
func TestProgressEventFromProgram(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	c.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)
	c.createSession("prog", cmdBlock("/bin/sh", "-c", `printf '\033]9;4;1;40\007\033]9;done\007'; exec sleep 600`))
	var names []string
	c.until(5*time.Second, func(e event) bool {
		if e.Name == "progress_report" || e.Name == "desktop_notification" {
			names = append(names, e.Name+" "+string(e.Payload))
		}
		return e.Name == "desktop_notification"
	})
	if len(names) != 2 || !strings.Contains(names[0], `"progress":40`) || !strings.Contains(names[1], `"body":"done"`) {
		t.Errorf("events = %q", names)
	}
}
