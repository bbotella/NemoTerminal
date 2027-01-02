// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"
	"regexp"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

var mediaType = regexp.MustCompile(`^([a-z0-9!#$&^_.+-]+/([a-z0-9!#$&^_.+-]+|\*)|\*/\*)$`)

func (r *runtime) setOpenHandler(key string, v lua.LValue) {
	if key == "open.handlers" {
		t, ok := v.(*lua.LTable)
		if !ok || t.Len() > 0 {
			r.diag("error", "rex.set: open.handlers requires a table keyed by media type")
			return
		}
		t.ForEach(func(name, val lua.LValue) {
			if name.Type() != lua.LTString {
				r.diag("error", "rex.set: open.handlers requires string keys")
				return
			}
			r.setOpenHandler("open.handlers."+name.String(), val)
		})
		return
	}
	media := strings.ToLower(strings.TrimPrefix(key, "open.handlers."))
	if !mediaType.MatchString(media) {
		r.diag("warning", fmt.Sprintf("setting: %s: invalid media type %q, entry ignored", key, media))
		return
	}
	name, ok := v.(lua.LString)
	if v != lua.LFalse && (!ok || !strings.Contains(string(name), ".") || !moduleName.MatchString(string(name))) {
		r.diag("warning", "setting: "+key+": expected a full flavor name, entry ignored")
		return
	}
	var value any = string(name)
	if v == lua.LFalse {
		value = false
	}
	r.cfg.Settings = append(r.cfg.Settings, Setting{Key: "open.handlers." + media, Value: value, Source: relativize(r.dir, r.where())})
}

// OpenHandler returns the closest configured match. A later false removes
// that one override without undoing a broader wildcard.
func (c *Config) OpenHandler(media string) string {
	if c == nil {
		return ""
	}
	media = strings.ToLower(media)
	family, _, _ := strings.Cut(media, "/")
	for _, pattern := range []string{media, family + "/*", "*/*"} {
		for i := len(c.Settings) - 1; i >= 0; i-- {
			v := c.Settings[i]
			if v.Key != "open.handlers."+pattern {
				continue
			}
			if name, ok := v.Value.(string); ok {
				return name
			}
			break
		}
	}
	return ""
}
