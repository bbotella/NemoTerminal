# 005: server core

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated. The wire envelope is in
`../../protocols/control-rpc.md`; method shapes are in `../../api/methods/`.

## Goal
A `nemo server run` process that listens on a local socket and answers the control protocol well enough
for the reference `rex` CLI and the `nemo` CLI to work against it.

## Requirements

### SRV-LISTEN-001: Default endpoint
Verification: conformance
Without `--listen`, the server MUST listen on `$NEMO_RUNTIME_DIR/server.sock`. When that variable is unset,
the default directory is `~/Library/Application Support/nemo` on macOS and `$XDG_RUNTIME_DIR/nemo` (falling
back to `~/.local/state/nemo/run`) elsewhere. (nemo-choice: Rex uses its own directory, and nemo must not
collide with it.)

### SRV-LISTEN-002: Listen flag
Verification: conformance
`--listen ENDPOINT` accepts `unix://PATH` (percent-encoded) or a bare absolute path. The socket file MUST be
created with mode 0600 (`--socket-mode` changes it). A stale socket with no listener MUST be replaced; a path that holds
anything other than a socket MUST make startup fail and MUST NOT be removed; a live
one MUST make startup fail with exit code 1 and the message `server already running at ENDPOINT`.

### SRV-LISTEN-003: Peer identity
Verification: unit
For each Unix-socket connection, the server MUST read the peer's uid, gid and pid (LOCAL_PEERCRED/
LOCAL_PEERPID on macOS, SO_PEERCRED on Linux). It MUST refuse peers whose uid differs from the server's
own uid (personal server mode) by closing the connection before the upgrade.
The principal is reported as `{"kind":"peer","transport":"unix","display":"uid N","uid":N,"gid":G,"pid":P}`.

### SRV-HS-001: Hello and welcome
Verification: diff
The server MUST implement PROTO-HELLO-001/002. The welcome's `client.id` is a fresh `client:` UUIDv7, and
`reconnect_token` is 16 random bytes encoded as unpadded base64url (22 characters).

### SRV-HS-002: Response watermark
Verification: diff
Each response's `seq` MUST equal the `seq` of the last event the connection had been sent when the request
was received (0 if none). This resolves control-rpc Q1: it matches every observed trace.

### SRV-DISPATCH-001: Unknown method
Verification: diff
An unknown method MUST produce the error `{"code":"method_not_found","status":404,"message":…}`.

### SRV-DISPATCH-002: Ordering
Verification: unit
Requests on one connection MUST be handled one at a time, in arrival order. Events MUST be written to the
connection in the order they were emitted, and every event emitted while a request runs MUST be written
before that request's response.

### SRV-DISPATCH-003: Slow clients
Verification: unit
Source: nemo-choice. The outbound queue of one connection is bounded at 64 MiB. A client that falls
further behind is disconnected: the server sends close code 1008 ("client too slow"), but a client whose
socket buffer is full cannot receive it, and the connection is then cut, possibly inside a message. Its
queued messages are dropped; messages are never reordered or interleaved.

### SRV-STATUS-001: server.status
Verification: diff
`server.status` returns `pid`, `instance_id` (UUID chosen at start), `host_id` (a UUID that stays the same
on this machine, stored in the state directory), `started_at` (RFC 3339 UTC), `exit_empty`, `session_count`,
`tailscale:{"state":"disabled","allow_tailnet_members":false}`, `pairing:{"state":"off"}`, `api_revision`,
`config:{"generation":N,"hash":SHA256-of-config-bytes}`, and `listeners`, where each entry is
`{endpoint,addresses,transport,admission,primary}`.

### SRV-VERSION-001: server.version
Verification: diff
`server.version` returns `{"rex_version":V,"platform":"GOOS_GOARCH","commit":C,"built_at":T,"dirty":B,
"api_revision":31}`. nemo reports its own version in `rex_version`, a field name kept for compatibility, and
adds `"nemo_version":V` (nemo-extension).

### SRV-WHOAMI-001: server.whoami
Verification: diff
`server.whoami` returns `{"principal":P,"account":USERNAME}`.

### SRV-API-001: Introspection
Verification: conformance
`help.all` (and `GET /api/help`) MUST list every method nemo implements, with the input and output schemas
from `spec/api/methods/`. Methods listed in `spec/api/` that nemo does not yet implement MUST answer
`not_supported`/501 rather than `method_not_found`, so that clients can tell the difference.

### SRV-LIFE-001: Stopping
Verification: conformance
SIGINT and SIGTERM MUST close all listeners, end every block's process group with SIGHUP, remove the socket
file and exit 0. `server.stop` (local-only) does the same after replying.

### SRV-LIFE-002: Exit when empty
Verification: conformance
With `--exit-empty`, the server MUST stop once it has no sessions and no control connections.
