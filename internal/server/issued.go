// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/rand"
	"encoding/json"
	"strconv"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// ticketResponse carries metadata internally. Serializing the result itself
// (including through Lua) always yields the normal payload.
type ticketResponse struct {
	body   any
	grants []proto.IssuedTicket
}

func (r ticketResponse) MarshalJSON() ([]byte, error) { return json.Marshal(r.body) }

func (tk *ticket) grant(ttl int64) proto.IssuedTicket {
	return proto.IssuedTicket{Ticket: tk.value, DataRefID: tk.dataRef, Subprotocol: tk.subprotocol,
		ExpiresInMS: ttl, ChannelNonce: strconv.FormatUint(tk.nonce, 10)}
}

func (tk *ticket) withGrant(body any, ttl int64) any {
	if !tk.report {
		return body
	}
	return ticketResponse{body, []proto.IssuedTicket{tk.grant(ttl)}}
}

func (tk *ticket) response(extra obj) any {
	ttl := ticketLifetime.Milliseconds()
	return tk.withGrant(append(o("ticket", tk.value, "expires_in_ms", ttl), extra...), ttl)
}

func (tk *ticket) accept() proto.Accept {
	acc := proto.Accept{Lifetime: uint32(ticketLifetime.Milliseconds()), Nonce: tk.nonce}
	_, _ = rand.Read(acc.ChannelID[:])
	return acc
}
