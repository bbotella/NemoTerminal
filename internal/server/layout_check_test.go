// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"
)

// covers: TREE-M-LAYOUT-001
func TestLayoutProblem(t *testing.T) {
	const sh = `{"block":{"flavor":"com.superlogical.terminal.shell"}}`
	for _, tc := range []struct {
		layout, msg string
		decoding    bool
	}{
		{sh, "", false},
		{`{"block":{}}`, "invalid block flavor: flavor is required", false},
		{`{}`, "layout must contain exactly one of block or split", false},
		{`{"block":{"flavor":"a.b"},"split":{"direction":"vertical","before":` + sh + `,"after":` + sh + `}}`, "layout must contain exactly one of block or split", false},
		{`{"split":{"direction":"vertical","before":{"block":{}},"after":{"block":{}}}}`, "layout split before: invalid block flavor: flavor is required", false},
		{`{"split":{"direction":"vertical","before":` + sh + `,"after":{"split":{"direction":"horizontal","before":{},"after":` + sh + `}}}}`, "layout split after: layout split before: layout must contain exactly one of block or split", false},
		{`{"split":{"direction":"vertical","before":{"block":{}},"after":{"split":{"direction":"up","before":{},"after":{}}}}}`, `unknown split direction "up"`, true},
		{`{"split":{"direction":"vertical","ratio":1,"before":{"block":{}},"after":` + sh + `}}`, "split ratio must be greater than 0 and less than 1", false},
		{`{"split":{"direction":"vertical","ratio":0,"before":` + sh + `,"after":` + sh + `}}`, "", false},
	} {
		var r layoutReq
		if err := json.Unmarshal([]byte(tc.layout), &r); err != nil {
			t.Fatal(err)
		}
		msg, decoding := layoutProblem(&r)
		if msg != tc.msg || decoding != tc.decoding {
			t.Errorf("%s: %q, %v; want %q, %v", tc.layout, msg, decoding, tc.msg, tc.decoding)
		}
	}
	for r, want := range map[float64]float64{0: 0.5, 0.3: 0.3} {
		if got := splitRatio(&r); got != want {
			t.Errorf("splitRatio(%v) = %v", r, got)
		}
	}
	if msg, _ := layoutProblem(nil); msg != "" {
		t.Errorf("no layout: %q", msg)
	}
	if e := flavorErr("com.superlogical.onboarding.onboarding"); e.Code != "not_supported" {
		t.Errorf("onboarding flavor: %+v", e)
	}
	if e := flavorErr("x.y"); e.Code != "not_found" || e.Message != `block flavor not found: "x.y"` {
		t.Errorf("unknown flavor: %+v", e)
	}
}
