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
The first message from the client MUST be:
```json
{"type":"hello","client":{"kind":"cli","platform":"macos","name":"rex","version":"1.0.1"},"api_revision":31}
```
`client.kind` is one of the client kinds (`cli` is observed; the apps use their own kinds). `api_revision`
is the newest API revision the client speaks.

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
the client resume its identity after reconnecting (see open question Q3).

### PROTO-HELLO-003: Revision floor
Verification: unit
nemo MUST implement API revision 31, as observed in Rex 1.0.1. A hello with a revision lower than nemo's
oldest supported revision MUST be refused with an `error` response to the first request, using code
`not_supported` (nemo-choice; the reference behaviour is not yet observed).

## Requests and responses

### PROTO-REQ-001: Request shape
Verification: unit
`{"type":"request","id":ID,"method":NAME,"payload":OBJECT}`. `id` is a string chosen by the client and
unique among its outstanding requests (the reference CLI uses `control-1`, `control-2`, …). `payload` MAY
be omitted when the method takes no arguments.

### PROTO-REQ-002: Success response
Verification: diff
`{"type":"response","id":ID,"seq":N,"payload":OBJECT}`, where `id` echoes the request's `id`.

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

### PROTO-REQ-005: Message size
Verification: unit
A message larger than `limits.max_message_bytes` MUST be refused by closing the connection with code 1009.

## Events

### PROTO-EVT-001: Event envelope
Verification: diff
`{"type":"event","seq":N,"payload":{"type":"session_event","payload":{"session_id":S,"event":{"type":T,"payload":P}}}}`.
Server-level events use other outer `payload.type` values (to be pinned in 008-events-wait).

### PROTO-EVT-002: Event sequence
Verification: unit
Event `seq` values on one connection MUST start at 1 and increase by exactly 1, with no gaps.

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
- **Q1:** What does `seq` in a response mean? Observed: `0` before any event, then `1` after 7 events had
  been delivered. Hypothesis: it is a per-session counter, not the connection event counter.
- **Q2:** Server-level event types and their envelopes.
- **Q3:** Semantics of `reconnect_token`: lifetime, and what it restores.
- **Q4:** Exact data-stream framing (`/api/data`, `rex.data.terminal.v1`). `rex block stream` is not
  implemented in Rex 1.0.1, so this needs a test client that uses `data.connect`.
