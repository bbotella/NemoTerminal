// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// jsonObj is a JSON object that keeps its key order, so that editing an
// agent's settings file leaves everything else as it was (CLI-SKILL-009).
type jsonObj struct {
	keys []string
	vals map[string]json.RawMessage
}

func newJSONObj() *jsonObj { return &jsonObj{vals: map[string]json.RawMessage{}} }

func parseJSONObj(data []byte) (*jsonObj, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	o := newJSONObj()
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, ok := tok.(string)
		if !ok {
			return nil, errors.New("bad object key")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		o.set(k, v)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON object")
	}
	return o, nil
}

func (o *jsonObj) get(k string) (json.RawMessage, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *jsonObj) set(k string, v json.RawMessage) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *jsonObj) del(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	for i, kk := range o.keys {
		if kk == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
}

func (o *jsonObj) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb := marshalRaw(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// marshalRaw encodes v without escaping <, > and &, so that commands and
// the user's own values are written back as they were.
func marshalRaw(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err) // only called with values that always encode
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

// hookHandler is the entry nemo adds to an agent's SessionStart hooks.
type hookHandler struct {
	Type          string `json:"type"`
	Command       string `json:"command"`
	Timeout       int    `json:"timeout"`
	StatusMessage string `json:"statusMessage,omitempty"`
}

// hookMarker identifies nemo's hook: its command runs this.
const hookMarker = "nemo __internal session-start"

// hookDoc is a parsed hooks file with nemo's handler located in it.
type hookDoc struct {
	flat   bool
	top    *jsonObj
	hooks  *jsonObj          // top["hooks"], nil if absent
	groups []json.RawMessage // hooks["SessionStart"]
	gi, hi int               // nemo's handler, or gi == -1
	found  json.RawMessage
}

func parseHookDoc(data []byte) (*hookDoc, error) { return parseAgentHookDoc(data, false) }
func parseAgentHookDoc(data []byte, flat bool) (*hookDoc, error) {
	d := &hookDoc{gi: -1, hi: -1, flat: flat}
	if len(bytes.TrimSpace(data)) == 0 {
		d.top = newJSONObj()
		return d, nil
	}
	top, err := parseJSONObj(data)
	if err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	d.top = top
	key := "hooks"
	if flat {
		key = skillName
	}
	raw, ok := top.get(key)
	if !ok {
		return d, nil
	}
	if d.hooks, err = parseJSONObj(raw); err != nil {
		return nil, fmt.Errorf(`"hooks" is not an object`)
	}
	raw, ok = d.hooks.get("SessionStart")
	if !ok {
		return d, nil
	}
	if err := json.Unmarshal(raw, &d.groups); err != nil {
		return nil, fmt.Errorf(`"hooks.SessionStart" is not an array`)
	}
	for gi, g := range d.groups {
		if flat {
			var h hookHandler
			if json.Unmarshal(g, &h) == nil && strings.Contains(h.Command, hookMarker) {
				d.gi, d.found = gi, g
				return d, nil
			}
			continue
		}
		var grp struct {
			Hooks []json.RawMessage `json:"hooks"`
		}
		if json.Unmarshal(g, &grp) != nil {
			continue
		}
		for hi, h := range grp.Hooks {
			var hh struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(h, &hh) == nil && strings.Contains(hh.Command, hookMarker) {
				d.gi, d.hi, d.found = gi, hi, h
				return d, nil
			}
		}
	}
	return d, nil
}

// matches reports whether nemo's handler in the file equals want.
func (d *hookDoc) matches(want hookHandler) bool {
	if d.gi < 0 {
		return false
	}
	var a, b any
	wb := marshalRaw(want)
	if json.Unmarshal(d.found, &a) != nil || json.Unmarshal(wb, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// editGroup rewrites group gi's "hooks" list with fn.
func (d *hookDoc) editGroup(gi int, fn func([]json.RawMessage) []json.RawMessage) error {
	g, err := parseJSONObj(d.groups[gi])
	if err != nil {
		return err
	}
	var list []json.RawMessage
	if raw, ok := g.get("hooks"); ok {
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
	}
	list = fn(list)
	if len(list) == 0 {
		d.groups = append(d.groups[:gi], d.groups[gi+1:]...)
		return nil
	}
	lb := marshalRaw(list)
	g.set("hooks", lb)
	gb, _ := g.MarshalJSON()
	d.groups[gi] = gb
	return nil
}

// install puts want in place of nemo's handler, or adds it in a new group.
func (d *hookDoc) install(want hookHandler) error {
	wb := marshalRaw(want)
	if d.flat {
		if d.gi < 0 {
			d.groups = append(d.groups, wb)
		} else {
			d.groups[d.gi] = wb
		}
		return nil
	}
	if d.gi >= 0 {
		hi := d.hi
		return d.editGroup(d.gi, func(l []json.RawMessage) []json.RawMessage { l[hi] = wb; return l })
	}
	g := newJSONObj()
	lb := marshalRaw([]json.RawMessage{wb})
	g.set("hooks", lb)
	gb, _ := g.MarshalJSON()
	d.groups = append(d.groups, gb)
	return nil
}

// remove deletes nemo's handler and any container it leaves empty.
func (d *hookDoc) remove() error {
	if d.gi < 0 {
		return nil
	}
	if d.flat {
		d.groups = append(d.groups[:d.gi], d.groups[d.gi+1:]...)
		return nil
	}
	hi := d.hi
	return d.editGroup(d.gi, func(l []json.RawMessage) []json.RawMessage { return append(l[:hi], l[hi+1:]...) })
}

// encode serialises the file with two-space indentation.
func (d *hookDoc) encode() ([]byte, error) {
	if d.hooks == nil {
		d.hooks = newJSONObj()
	}
	if len(d.groups) == 0 {
		d.hooks.del("SessionStart")
	} else {
		gb := marshalRaw(d.groups)
		d.hooks.set("SessionStart", gb)
	}
	key := "hooks"
	if d.flat {
		key = skillName
	}
	if len(d.hooks.keys) == 0 {
		d.top.del(key)
	} else {
		hb, _ := d.hooks.MarshalJSON()
		d.top.set(key, hb)
	}
	raw, _ := d.top.MarshalJSON()
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
