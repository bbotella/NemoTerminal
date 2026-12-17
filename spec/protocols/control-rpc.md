# Control protocol (`rex.control.v1`)

Status: draft. Source: rex-observed (Rex 1.0.1, traced with `tools/sockproxy`), unless a requirement says
otherwise. Method payloads are defined by the schemas in `spec/api/methods/`.

## Transport

### PROTO-WS-001: WebSocket over HTTP/1.1
Verification: diff
The control channel MUST be a WebSocket (RFC 6455) reached by an HTTP/1.1 `GET /api/control` upgrade
request, on any listener (Unix socket, named pipe or TCP). The server MUST select the subprotocol
`rex.control.v1` when the client offers it, and MUST reject an upgrade that offers no subprotocol it
supports.

### PROTO-WS-002: Host header
Verification: unit
On local sockets, the server MUST accept any `Host` value. The reference client sends `Host: rex`.

### PROTO-WS-003: Compression
Verification: diff
The server MUST support `permessage-deflate` with `client_no_context_takeover` and
`server_no_context_takeover`. It MAY compress any message; the reference server compresses larger replies.
Clients MUST accept both compressed and uncompressed messages.

### PROTO-WS-004: Framing
Verification: unit
Every protocol message MUST be exactly one JSON object carried in one WebSocket text message (which may be
split into several frames). Binary messages on the control channel are not used and MUST be rejected with
close code 1003.

### PROTO-WS-005: Other HTTP paths
Verification: diff
The server MUST also route `GET /api/data` (the data stream, see `data-stream.md`) and `GET /api/help`.
It SHOULD serve `GET /llms.txt` and `GET /llms.html` with an API overview.

## Handshake

### PROTO-HELLO-001: Client hello
Verification: diff
The first message from the client MUST be a `hello` object with these fields:
- `type`: the string `"hello"` (required).
- `client`: an object (required) describing the client:
  - `kind`: one of the client kinds (required; `cli` is observed, the apps use their own kinds);
  - `platform`: the client's operating system, e.g. `macos` or `linux`;
  - `name`: the client program's name, e.g. `rex` or `nemo`;
  - `version`: the client program's version string.
- `api_revision`: an integer (required), the newest API revision the client speaks.
- `reconnect_token`: optional, the token of an earlier welcome, to take that client back
  (SRV-CLIENT-005). The reference sends it after `type`.

`platform`, `name` and `version` are informational: the server MUST NOT reject a hello because of their
values. Each client reports its own values; nemo's CLI reports `"name":"nemo"` and its own version and
platform, never the reference client's. Example observed from the reference CLI (illustrative only):
```json
{"type":"hello","client":{"kind":"cli","platform":"macos","name":"rex","version":"1.0.1"},"api_revision":31}
```

### PROTO-HELLO-002: Server welcome
Verification: diff
The server MUST answer the hello with:
```json
{"type":"welcome","protocol":"rex.control.v1","limits":{"max_message_bytes":1048576},
 "client":{"id":"client:<uuidv7>","reconnect_token":"<22 chars base64url>"},
 "api_revision":31,"api_server_revision":31}
```
`api_revision` is the revision both sides will use (the lower of the two). `api_server_revision` is the
server's own newest revision. `client.id` identifies this connection as a client. `reconnect_token` lets
a later connection take this client back (SRV-CLIENT-005); a welcome that did so adds `"resumed": true` to
`client`, after the token.

### PROTO-HELLO-003: Revision negotiation
Verification: unit
Source: rex-observed (probed on Rex 1.0.1 with revisions 0, 5, 31 and 99). nemo MUST implement API
revision 31. The connection uses the lower of the client's `api_revision` and 31, and the welcome reports
it in `api_revision`; a revision of 0 (or none) is accepted, and `api_revision` is then left out of the
welcome. `api_server_revision` is always 31. No hello is refused for its revision.

## Requests and responses

### PROTO-REQ-001: Request shape
Verification: unit
`{"type":"request","id":ID,"method":NAME,"payload":OBJECT}`. `id` is a string chosen by the client and
unique among its outstanding requests (the reference CLI uses `control-1`, `control-2`, …). `payload` MAY
be omitted when the method takes no arguments.

### PROTO-REQ-002: Success response
Verification: diff
`{"type":"response","id":ID,"seq":N,"payload":OBJECT}`, where `id` echoes the request's `id`. `seq` is a
watermark: the `seq` of the last event already sent on this connection when the request arrived, or 0 if
none (SRV-HS-002; this closes Q1). Error responses (PROTO-REQ-003) carry the same watermark.

### PROTO-REQ-003: Error response
Verification: diff
`{"type":"response","id":ID,"seq":N,"error":{"code":CODE,"message":TEXT,"status":HTTPSTATUS}}`.
Observed pairs: `session_not_found`/404 and `method_not_found`/404. Every other error code MUST be
paired with the same HTTP-style status Rex uses; each pair is pinned by a differential scenario as the
methods that produce it are implemented.

### PROTO-REQ-004: Unknown request fields
Verification: diff
Unknown fields in a request payload MUST be ignored, not rejected. Rex 1.0.1 accepts
`session.create {"bogus":1}`, even though its published schemas set `additionalProperties: false`.
Consequently, wherever nemo validates a request payload against the `input_schema` in `spec/api/` (at
run time or in the L5 contract checks, validation.md §2), it MUST do so with `additionalProperties`
relaxed: unknown fields are ignored, while the declared fields keep their types, enums, required lists
and limits.

### PROTO-REQ-005: Message size
Verification: unit
A message larger than `limits.max_message_bytes` MUST be refused by closing the connection with code 1009.

## Events

### PROTO-EVT-001: Event envelope
Verification: diff
`{"type":"event","seq":N,"payload":{"type":"session_event","payload":{"session_id":S,"event":{"type":T,"payload":P}}}}`.
Server-level events use other outer `payload.type` values (to be pinned in 008-events-wait).

### PROTO-EVT-002: Event sequence
Source: nemo-choice (consistent with every trace so far; to be pinned by a differential scenario in
008-events-wait)
Verification: unit
Event `seq` values on one connection MUST start at 1 and increase by exactly 1, with no gaps. The counter
belongs to the connection, not to a session: a connection attached to several sessions numbers all its
events in one sequence. Response `seq` values are watermarks into this sequence (PROTO-REQ-002).

### PROTO-EVT-003: Subscription by attach
Verification: diff
A connection receives a session's events after `session.attach` succeeds for that session.
`block_event` wraps events from a block's creator:
`{"block_id":B,"creator_name":"com.superlogical.terminal","name":E,"payload":P}`.

## Connection lifecycle

### PROTO-LIFE-001: One connection per CLI command
Verification: diff
The reference CLI opens one connection per command, sends `hello`, makes its requests and closes with
code 1000. nemo's CLI MUST behave the same way, so that server-side client events match.

## Open questions (settled by later scenarios)
- **Q1 (closed):** What does `seq` in a response mean? Resolved by SRV-HS-002
  (`spec/features/005-server-core/spec.md`): it is the watermark, the `seq` of the last event already sent
  on that connection when the request arrived (0 if none). This matches every observed trace; see
  PROTO-REQ-002 and PROTO-EVT-002.
- **Q2:** Server-level event types and their envelopes.
- **Q3 (closed):** Semantics of `reconnect_token`: settled by SRV-CLIENT-005
  (`spec/features/005-server-core/spec.md`). A token works once, while the server still holds its client
  (connected, or lost for up to 60 seconds); it restores the client's identity, sessions and the blocks it
  lost.
- **Q4:** Exact data-stream framing (`/api/data`, `rex.data.terminal.v1`). `rex block stream` is not
  implemented in Rex 1.0.1, so this needs a test client that uses `data.connect`.
