// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	apispec "github.com/bbotella/NemoTerminal/spec/api"
)

// requiredFields are, for each session method the reference checks against
// its input schema, the fields that schema requires, in its order
// (TREE-M-REQUIRED-001).
var requiredFields = func() map[string][]string {
	// These session methods check their fields in their own words.
	own := map[string]bool{
		"session.attach_all": true, "session.bootstrap": true, "session.transfer_window": true,
	}
	out := map[string][]string{}
	entries, _ := fs.ReadDir(apispec.FS, "methods")
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		if (!strings.HasPrefix(name, "session.") && !strings.HasPrefix(name, "server.tailscale.") && !strings.HasPrefix(name, "server.pairing.")) || own[name] {
			continue
		}
		b, _ := fs.ReadFile(apispec.FS, path.Join("methods", e.Name()))
		var m struct {
			Input struct {
				Required []string `json:"required"`
			} `json:"input_schema"`
		}
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		var req []string
		for _, f := range m.Input.Required {
			if f != "session_id" { // read by the router (TREE-ID-002)
				req = append(req, f)
			}
		}
		if len(req) > 0 {
			out[name] = req
		}
	}
	return out
}()

// checkRequired refuses a request that leaves out fields its schema
// requires. A field sent as null is present. Called after the session
// checks, before the method runs (TREE-M-REQUIRED-001).
func checkRequired(method string, f reqFields) *proto.Error {
	var missing []string
	for _, name := range requiredFields[method] {
		if _, ok := f[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	quoted := make([]string, len(missing))
	for i, m := range missing {
		quoted[i] = fmt.Sprintf("%q", m)
	}
	return proto.Errorf("bad_request", "validating input: validating root: required: missing properties: [%s]", strings.Join(quoted, " "))
}
