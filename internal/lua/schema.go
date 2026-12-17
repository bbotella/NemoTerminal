// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"bytes"
	"encoding/json"
	"slices"
	"sort"
)

// Schema is a JSON Schema held as a map, written with its keywords in the
// order the reference writes action arguments: type, items, properties,
// required, additionalProperties, minimum, maximum, then any others by
// name (CFG-KEYMAP-004). Nested schemas are written the same way; the
// names under properties keep their sorted order.
type Schema map[string]any

var schemaKeyOrder = []string{"type", "items", "properties", "required", "additionalProperties", "minimum", "maximum"}

// MarshalJSON implements json.Marshaler.
func (s Schema) MarshalJSON() ([]byte, error) {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	rank := func(k string) int {
		if i := slices.Index(schemaKeyOrder, k); i >= 0 {
			return i
		}
		return len(schemaKeyOrder)
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, rj := rank(keys[i]), rank(keys[j])
		if ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		v := s[k]
		switch k {
		case "items":
			if m, ok := v.(map[string]any); ok {
				v = Schema(m)
			}
		case "properties":
			if m, ok := v.(map[string]any); ok {
				props := map[string]any{}
				for name, p := range m {
					if pm, ok := p.(map[string]any); ok {
						p = Schema(pm)
					}
					props[name] = p
				}
				v = props
			}
		}
		vb, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
