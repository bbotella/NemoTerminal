// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package proto holds the wire types of the control protocol
// (spec/protocols/control-rpc.md). It is shared by the server and every
// client, so it must not import server packages (ARCH-BOUNDARY-001).
package proto

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	// Subprotocol is the WebSocket subprotocol of the control channel (PROTO-WS-001).
	Subprotocol = "rex.control.v1"
	// ControlPath is the HTTP path of the control channel.
	ControlPath = "/api/control"
	// DataPath is the HTTP path of the data stream (PROTO-WS-005).
	DataPath = "/api/data"
	// HelpPath serves the API description.
	HelpPath = "/api/help"
	// APIRevision is the newest API revision nemo implements (PROTO-HELLO-003).
	APIRevision = 77
	// MaxMessageBytes is the largest protocol message accepted (PROTO-REQ-005).
	MaxMessageBytes = 1 << 20
)

// ClientInfo describes a client in its hello (PROTO-HELLO-001).
type ClientInfo struct {
	Kind     string `json:"kind,omitempty"`
	Platform string `json:"platform,omitempty"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Label    string `json:"label,omitempty"`
}

// Hello is the first message a client sends.
type Hello struct {
	Type string `json:"type"` // "hello"
	// ReconnectToken, when set, asks to take back the client that the
	// token was issued to (SRV-CLIENT-005). Any JSON value is accepted;
	// only a string can match.
	ReconnectToken json.RawMessage `json:"reconnect_token,omitempty"`
	Client         ClientInfo      `json:"client"`
	APIRevision    int             `json:"api_revision"`
}

// Token returns the hello's reconnect token, or "" when it has none or it
// is not a string.
func (h Hello) Token() string {
	var s string
	if json.Unmarshal(h.ReconnectToken, &s) != nil {
		return ""
	}
	return s
}

// Welcome answers a hello (PROTO-HELLO-002).
type Welcome struct {
	Type              string        `json:"type"` // "welcome"
	Protocol          string        `json:"protocol"`
	Limits            Limits        `json:"limits"`
	Client            WelcomeClient `json:"client"`
	Features          []string      `json:"features,omitempty"`
	APIRevision       int           `json:"api_revision,omitempty"`
	APIServerRevision int           `json:"api_server_revision"`
}

// Limits are the connection limits announced in the welcome.
type Limits struct {
	MaxMessageBytes int `json:"max_message_bytes"`
}

// WelcomeClient is the identity the server assigns to the connection.
type WelcomeClient struct {
	ID             string `json:"id"`
	ReconnectToken string `json:"reconnect_token"`
	Resumed        bool   `json:"resumed,omitempty"` // the hello took back an existing client (SRV-CLIENT-005)
}

// Message is any protocol message. Only the fields relevant to its Type are
// set; Payload and Error stay raw so that each side decodes them lazily.
type Message struct {
	Type          string          `json:"type"`
	ID            string          `json:"id,omitempty"`
	Method        string          `json:"method,omitempty"`
	Seq           *int64          `json:"seq,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
	Error         *Error          `json:"error,omitempty"`
	ForwardedFor  string          `json:"forwarded_for,omitempty"`
	IssuedTickets []IssuedTicket  `json:"issued_tickets,omitempty"`
}

// IssuedTicket identifies the stream granted by a forwarded call. The nonce
// is a decimal string so a relay can preserve every bit through JSON.
type IssuedTicket struct {
	Ticket       string `json:"ticket"`
	DataRefID    string `json:"data_ref_id"`
	Subprotocol  string `json:"subprotocol,omitempty"`
	ExpiresInMS  int64  `json:"expires_in_ms"`
	ChannelNonce string `json:"channel_nonce"`
}

// Error is the error object of a failed response (PROTO-REQ-003).
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s (status=%d code=%s)", e.Message, e.Status, e.Code)
}

// Errorf builds an Error with a status taken from the code's table.
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Status: StatusOf(code)}
}

// statuses pairs each error code with the HTTP-style status Rex uses.
var statuses = map[string]int{
	"bad_request":              400,
	"refused":                  403,
	"blocked_by_device_policy": 403,
	"not_found":                404,
	"session_not_found":        404,
	"method_not_found":         404,
	"conflict":                 409,
	"too_large":                413,
	"timeout":                  504,
	"not_supported":            501,
	"client_unavailable":       503,
	"block_unavailable":        503,
	"internal":                 500,
}

// StatusOf returns the status paired with an error code (500 when unknown).
func StatusOf(code string) int {
	if s, ok := statuses[code]; ok {
		return s
	}
	return 500
}

// NewID returns a new object ID of the given kind, "<kind>:<uuidv7>" (TREE-ID-001).
func NewID(kind string) string {
	return kind + ":" + uuid.Must(uuid.NewV7()).String()
}

// IDKind returns the kind prefix of an ID, or "" if it has none.
func IDKind(id string) string {
	k, _, ok := strings.Cut(id, ":")
	if !ok {
		return ""
	}
	return k
}

// IsID reports whether s is a well-formed ID of the given kind.
func IsID(s, kind string) bool {
	k, rest, ok := strings.Cut(s, ":")
	if !ok || k != kind {
		return false
	}
	_, err := uuid.Parse(rest)
	return err == nil && len(rest) == 36
}

// NewToken returns 16 random bytes as unpadded base64url (SRV-HS-001).
func NewToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// Int64 returns a pointer to v, for Message.Seq.
func Int64(v int64) *int64 { return &v }
