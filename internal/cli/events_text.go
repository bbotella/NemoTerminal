// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// eventText renders one event frame as a line for people (EVT-TEXT-001):
// time, event type, the object it is about, then details.
func eventText(raw []byte, now time.Time) string {
	var outer struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(raw, &outer) != nil {
		return ""
	}
	typ, sid := outer.Type, ""
	var p map[string]json.RawMessage
	_ = json.Unmarshal(outer.Payload, &p)
	if outer.Type == "session_event" {
		var se struct {
			SessionID string `json:"session_id"`
			Event     struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			} `json:"event"`
		}
		_ = json.Unmarshal(outer.Payload, &se)
		typ, sid = se.Event.Type, se.SessionID
		p = nil
		_ = json.Unmarshal(se.Event.Payload, &p)
	} else {
		sid = str(p["session_id"])
	}
	ref := func(id string) string {
		if id == "" {
			return "none"
		}
		return "…" + shortID(id)
	}
	subject, detail := ref(sid), ""
	switch typ {
	case "client_connected", "client_disconnected":
		var pr struct {
			Display string `json:"display"`
		}
		_ = json.Unmarshal(p["principal"], &pr)
		detail = strings.TrimSpace(pr.Display + " client " + ref(str(p["client_id"])))
	case "block_event":
		var b bytes.Buffer
		_ = json.Compact(&b, p["payload"])
		subject = ref(str(p["block_id"]))
		detail = str(p["creator_name"]) + "." + str(p["name"]) + " " + b.String()
	case "block_created", "block_closed":
		subject, detail = ref(str(p["block_id"])), "session "+ref(sid)
	case "block_owner_changed":
		subject = ref(str(p["block_id"]))
		detail = "owner " + ref(str(p["owner"])) + " previous " + ref(str(p["previous"])) + " reason " + str(p["reason"])
	case "session_view_changed":
		detail = "revision " + string(p["revision"])
	case "session_label_changed":
		subject += " (" + str(p["label"]) + ")"
		detail = "label " + str(p["label"])
	case "window_created":
		subject, detail = ref(str(p["window_id"])), "label "+str(p["label"])+" session "+ref(sid)
	case "window_closed":
		subject, detail = ref(str(p["window_id"])), "session "+ref(sid)
	case "window_label_changed":
		subject, detail = ref(str(p["window_id"])), "label "+str(p["label"])
	case "active_window_changed":
		detail = "window " + ref(str(p["window_id"]))
	case "session_created":
		var sc struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		}
		_ = json.Unmarshal(p["session"], &sc)
		subject = ref(sc.ID) + " (" + sc.Label + ")"
	case "client_joined":
		var cl struct {
			ID   string `json:"client_id"`
			Info struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"info"`
		}
		_ = json.Unmarshal(p["client"], &cl)
		subject, detail = ref(cl.ID), strings.TrimSpace(cl.Info.Name+" "+cl.Info.Version)
	case "client_left":
		subject = ref(str(p["client_id"]))
	case "session_destroyed":
	default:
		var b bytes.Buffer
		if len(p) > 0 {
			raw, _ := json.Marshal(p)
			_ = json.Compact(&b, raw)
		}
		detail = b.String()
	}
	line := fmt.Sprintf("%s  %-30s%-26s%s", now.Format("15:04:05"), safe(typ), safe(subject), safe(detail))
	return strings.TrimRight(line, " ")
}

// str is a JSON string value, or "" for anything else.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}
