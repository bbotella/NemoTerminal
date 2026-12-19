// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// nemoMethods are nemo's own methods, which Rex servers lack. They are
// named nemo.* and left out of help.all, which lists the reference's API
// (SRV-API-001); clients that find method_not_found know they talk to Rex.
var nemoMethods = map[string]handler{
	nlua.TemplateListMethod: (*Server).mTemplateList,
}

// mTemplateList lists init.lua's templates (TUI-TPL-001), from the last
// load that ran to its end.
func (s *Server) mTemplateList(c *conn, payload json.RawMessage) (any, *proto.Error) {
	if err := decode(payload, &struct{}{}); err != nil {
		return nil, err
	}
	good, _, _ := s.configState().snapshot()
	ts := []clientcore.Template{}
	for _, t := range good.Templates {
		t.Source = "server"
		ts = append(ts, t)
	}
	return map[string]any{"templates": ts}, nil
}
