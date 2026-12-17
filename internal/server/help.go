// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"

	apispec "github.com/bbotella/NemoTerminal/spec/api"
)

// knownMethods are the methods the reference API defines. Those nemo has not
// implemented answer not_supported instead of method_not_found (SRV-API-001).
var knownMethods = func() map[string]bool {
	m := map[string]bool{}
	entries, _ := fs.ReadDir(apispec.FS, "methods")
	for _, e := range entries {
		m[strings.TrimSuffix(e.Name(), ".json")] = true
	}
	return m
}()

var (
	helpOnce  sync.Once
	helpBytes []byte
)

// helpJSON lists every implemented method with its schemas (SRV-API-001).
func helpJSON() []byte {
	helpOnce.Do(func() {
		var names []string
		for n := range methods {
			names = append(names, n)
		}
		sort.Strings(names)
		out := []json.RawMessage{}
		for _, n := range names {
			b, err := fs.ReadFile(apispec.FS, path.Join("methods", n+".json"))
			if err != nil {
				b, _ = json.Marshal(o("name", n, "invoke", map[string]string{"method": n}))
			}
			out = append(out, b)
		}
		helpBytes, _ = json.Marshal(o("http", map[string]string{
			"help_path": "/api/help", "control_path": "/api/control", "data_path": "/api/data",
		}, "methods", out, "block_types", blockTypesHelp()))
	})
	return helpBytes
}

// terminalAPI is the api object describe_block returns for terminal blocks
// (TREE-M-BLOCKS-001): the reference structure with nemo's own (empty)
// descriptions.
func terminalAPI() map[string]any {
	dir := path.Join("blocks", TerminalCreator)
	api := map[string]any{"events": map[string]any{}, "methods": map[string]any{}}
	if b, err := fs.ReadFile(apispec.FS, path.Join(dir, "_events.json")); err == nil {
		var ev map[string]any
		if json.Unmarshal(b, &ev) == nil {
			api["events"] = ev
		}
	}
	entries, _ := fs.ReadDir(apispec.FS, dir)
	ms := map[string]any{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "_") {
			continue
		}
		b, _ := fs.ReadFile(apispec.FS, path.Join(dir, e.Name()))
		var m map[string]any
		if json.Unmarshal(b, &m) == nil {
			ms[strings.TrimSuffix(e.Name(), ".json")] = m
		}
	}
	api["methods"] = ms
	return api
}
