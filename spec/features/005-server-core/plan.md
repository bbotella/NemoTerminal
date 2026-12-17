# 005 plan: server core

## Packages
- `pkg/proto`: envelope (`Message`, `Hello`, `Welcome`, `Error`), error codes and HTTP statuses, typed IDs
  (UUIDv7), constants (`rex.control.v1`, `/api/control`, revision 31, 1 MiB limit). No server imports
  (ARCH-BOUNDARY-001).
- `pkg/clientcore`: endpoint parsing, `Dial` (WebSocket over Unix socket, permessage-deflate without
  context takeover), `Call`, the event channel, key parsing. Used by the CLI and by server tests.
- `internal/server`: `Server` (listener, peer admission, HTTP mux, stop), `conn` (one per client: read
  loop dispatching requests one at a time, an ordered outbound queue bounded in bytes, `seq` and
  watermark), `methods.go` (dispatch table), peer credentials per OS.
- `internal/cli`: cobra commands; `server run|stop|status`.

## Key decisions (constitution check)
- §5 language and licences: Go; coder/websocket (ISC), creack/pty (MIT), cobra (Apache-2.0), google/uuid
  (BSD-3). No copyleft.
- One mutex (`Server.mu`) guards the tree. `conn.mu` is a leaf lock. No blocking I/O under `Server.mu`
  (TERM-WRITE-002, TERM-CLOSE-001).
- Replies keep the reference's key order with an ordered object type (`obj`), because clients print
  replies as received.

## Test plan
- Unit (in-process server, `internal/server/*_test.go`): SRV-LISTEN-002/003, SRV-HS-001/002,
  SRV-DISPATCH-001/002/003, SRV-LIFE-001/002, PROTO-HELLO-003.
- Fuzz: control-message and hello decoding (`pkg/proto`), request payloads into dispatch.
- Conformance (`spec/behavior`, three modes): status, whoami and version output.
