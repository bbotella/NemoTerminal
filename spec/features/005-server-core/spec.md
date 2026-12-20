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
`reconnect_token` is 16 random bytes encoded as unpadded base64url (22 characters); a hello that takes a
client back gets that client's ID and `"resumed": true` (SRV-CLIENT-005).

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
before that request's response. Two kinds of request answer later without holding up the ones after
them: `client.perform` (CFG-PERFORM-002), and `client.key` and `client.action`, which run Lua that may wait
on a client; those two keep their arrival order among themselves, each starting once the previous has answered. A late response's `seq`
is the last event sent before it.

### SRV-DISPATCH-003: Slow clients
Verification: unit
Source: nemo-choice. The outbound queue of one connection is bounded at 64 MiB. A client that falls
further behind is disconnected: the server sends close code 1008 ("client too slow"), but a client whose
socket buffer is full cannot receive it, and the connection is then cut, possibly inside a message. Its
queued messages are dropped; messages are never reordered or interleaved.

### SRV-PROCS-001: Threads for Go code
Verification: unit
Source: nemo-choice. `nemo server run` lets at most four threads run its Go code at the same time. When
`GOMAXPROCS` is set in its environment, that value is used instead. The server's work comes in small pieces,
and with one thread for each core the idle threads cost more CPU looking for work than the work itself costs.
Fewer threads served many busy clients faster, and busy terminals with less CPU. Threads blocked in system
calls or C code do not count toward the limit.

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
`not_supported`/501 rather than `method_not_found`, so that clients can tell the difference. Methods named
`nemo.*` are nemo's own (`nemo.template.list`, TUI-TPL-001); they are left out of `help.all`, which
describes the reference's API, and a client that gets `method_not_found` for one is talking to Rex.

### SRV-LIFE-001: Stopping
Verification: conformance
SIGINT and SIGTERM MUST close all listeners, end every block's process group with SIGHUP, remove the socket
file and exit 0. `server.stop` (local-only) does the same after replying.

### SRV-LIFE-002: Exit when empty
Verification: conformance
With `--exit-empty`, the server MUST stop as soon as both its session list and its set of control connections are empty.

### SRV-API-002: Block methods in introspection
Verification: conformance
`help.all` also carries `block_types`: one entry per block creator nemo implements, with `creator`,
`flavors` (full flavor names) and `methods`. Each method entry has `name` (short), `invoke.method` (the full
`CREATOR.NAME`), the schemas recorded in `spec/api/blocks/` (`args_schema`, then `output_schema`) and,
for a method that offers actions, `actions` in the form of TREE-M-BLOCKS-002. The reference's
`validation_notes` are not carried. All four creators are listed (fs, onboarding, terminal, tunnel), sorted
by name, each with its flavors as `spec/api/blocks/CREATOR/_flavors.json` records them.

### SRV-CREATOR-001: block_creator.list
Verification: conformance
`block_creator.list` returns `{"creators":[…]}`, one entry per creator, sorted by name. An
entry has `name`, `title`, `description`, `host_id` (the server's host ID), `flavors` (each with `name`,
`flavor`, `title`, `description` and `options_schema`) and `api` (the same object `describe_block`
reports). Titles and descriptions are nemo's own words. nemo lists the four creators the reference does:
`com.superlogical.fs`, `com.superlogical.onboarding`, `com.superlogical.terminal` and
`com.superlogical.tunnel`. Options schemas and events are those `spec/api/blocks/` records
(`_flavors.json`, `_events.json`), except the shell's options schema, which lists the options nemo acts on.

### SRV-HOSTS-001: hosts.list
Verification: conformance
A server with no hosts answers `{"hosts": [], "hash": "4f53cda1…"}` (the hash of `[]`); the Rex app asks
for the list once it connects. The host list itself is specified in 019 (HOSTS-LIST-001 and the rest).

### SRV-CLIENT-001: client.list
Verification: conformance
`client.list` returns `{"clients":[…]}`, the open control connections in the order they connected. Each
client has `client_id`, `info` (`kind`, `platform`, `name`, `version`, and `label` when set),
`principal`, `connected_at` (RFC 3339 with the local offset and microseconds), `connection_state`
(`connected`, or `lost` followed by `connection_lost_at` in the same form, SRV-CLIENT-004) and, when it is
attached to any session, `session_ids` in session order. The optional
`kinds` keeps only clients whose `info.kind` is listed. The optional `session_id` keeps only the clients
attached to that session; it does not need the caller to be attached, and an unknown session fails with
`session_not_found`.

### SRV-CLIENT-002: client.inspect
Verification: conformance
`client.inspect {client_id}` returns `{"client":CLIENT}` in the `client.list` form. A missing
`client_id`, or one that does not start with `client:`, fails with `bad_request`; an unknown one fails
with `not_found`. nemo clients offer no actions, so the reply never has `actions`.

### SRV-CLIENT-003: client.set_label
Verification: conformance
`client.set_label {label}` sets the calling connection's label and returns `{}`. Spaces at both ends are
dropped first, and an empty result removes the label (a missing `label` counts as empty). A label over
64 bytes, not valid UTF-8, or holding a control character is refused with `bad_request`, and so is a
request that names a `client_id`. A change, and only a change, sends `client_changed {"client":CLIENT}` to connections
watching with `session.attach_all` scope `all`. A label given in the `hello` follows the same rules, but is
repaired instead of refused: cut to 64 bytes, or dropped when otherwise invalid. The hello's `kind` is kept
when it is `cli`, `app`, `agent` or `other`, and its `platform` when it is `macos`, `linux`, `windows`,
`freebsd`, `ios`, `web` or `other` (compared exactly); any other non-empty value is reported as `other`.
An empty `kind`, `platform`, `name` or `version` is left out of `info` (observed on Rex 1.0.1).

### SRV-CLIENT-004: Lost clients
Verification: unit, conformance
Source: rex-observed. When a connection ends without a WebSocket close frame (the peer died or the socket
broke) and the server did not end it itself, the client is kept for 60 seconds as lost, provided it was
attached to a session, followed the server with `session.attach_all`, or had installed scripts with
`client.set_script`; any other client leaves at once, as on a clean close. On the loss, each session the
client was attached to gets, in order, `client_connection_changed {client_id, principal,
connection_state: "lost", connection_lost_at}`, then `block_owner_changed {block_id, previous, reason:
"lost"}` for every block it owned, then one `session_view_changed` when a placed block was released.
Watchers of the whole server get nothing more. While lost, the client keeps its place in `client.list`,
`client.inspect` and `session.list_clients` with `connection_state: "lost"` and `connection_lost_at`
(after `connection_state`), keeps its `session_ids`, still resolves as a `client` target (and as the
default `app` client), and `client.perform` on it fails with `client_unavailable`, status 409, and the
message `"LABEL" is waiting to reconnect` (or `NAME VERSION is waiting to reconnect` without a label).
When the 60 seconds are up, each of its sessions gets `client_disconnected` and watchers get `client_left`,
as for a client that closed, but with no ownership changes. A new connection can take a lost client back
before then (SRV-CLIENT-005).

### SRV-CLIENT-005: Taking a client back
Verification: unit, conformance
Source: rex-observed (Rex 1.0.1; `rex forward new` sends the token after its connection drops). A hello
may carry `reconnect_token`, the token of the last welcome the client was given. When a client the server
still holds was given that token, lost or still connected, and the new connection is of the same user
(UID) as the client, the new connection becomes that client: the
welcome has the same `client.id`, a new `reconnect_token` and then `"resumed": true`, and the token shown
is spent. Any other token (unknown, spent, not a string, or of a client that has left, including one that
left at once on its drop or whose 60 seconds ran out) is ignored, and the connection is a new client, with
no `resumed` in its welcome. The client keeps its ID, `principal`, `connected_at`, its sessions (whose
events reach the new connection without a new `session.attach`, numbered from 1 there), its
`session.attach_all` scope and its scripts; its `info` becomes the new hello's, repaired as in
SRV-CLIENT-003, so a label set with `client.set_label` is lost unless the hello repeats it. Taking back a
lost client ends its 60 seconds; each session it is attached to gets, in session order,
`client_connection_changed {client_id, principal, connection_state: "connected"}`, then
`block_owner_changed {block_id, owner, reason: "restore"}` for each block it lost on the drop that no one
has taken or moved since, then one `session_view_changed` when one of those blocks is placed. Taking over
a client that is still connected cuts its old connection without a close frame and changes nothing in its
sessions: no event is sent, and it keeps its blocks. In both cases, when `info` changed, watchers with
scope `all` then get `client_changed {client}`; nothing else is announced (no `client_joined`,
`client_left`, `client_connected` or `client_disconnected`). None of these events is sent to the new
connection itself.

### CLI-API-001: api describe
Verification: conformance
`api describe METHOD` reads `help.all` and finds METHOD among the methods, then among the block methods by
their full name. Text output is the description (when there is one) and a blank line, `Method: NAME`, then
each of `Input schema:` (a block method's `args_schema` goes here too), `Output schema:`, `Request example:`,
`Response example:` and `Validation notes:` that the entry has, each after a blank line; schemas are
indented JSON and notes are `- ` lines. `--json` prints the entry itself. An unknown method exits 3 with
an error that points to `api list`.

### CLI-API-003: api list
Verification: conformance
`api list` reads `help.all` and prints a `METHOD DESCRIPTION` table of the methods, sorted by name, then a
blank line, `Block methods:` and a `CREATOR METHOD DESCRIPTION` table of the block methods by their full
name, sorted by creator and then name. Descriptions are printed whole. `-q` prints only the names, methods
first and then block methods by full name; `--json` prints the `help.all` reply.

### SRV-API-003: Method descriptions
Verification: unit
Every method and terminal block method in `help.all` carries a one-line `description` (after `name`), in
nemo's own words; the reference's descriptions are not copied, so only their presence is compared.

### SRV-API-004: A session's view of the API
Verification: conformance
Source: rex-observed. `session.help` needs a `session_id` (`netapi: decoding args for "session.help":
session_id is required`) of a session the caller is attached to (TREE-ID-002). It answers what `help.all`
answers, narrowed to the methods that act within one session: `http` (`help_path`, `control_path`,
`llms_txt_path` and `llms_html_path`, the last two empty), then `methods`, then `block_types` (as in
`help.all`). The methods come in the reference's order, not sorted, and their schemas are this view's own:
`session_id` may be null, and a few fields differ from `help.all` (fewer enums, another required field).
`tools/rexschema` records the order and schemas in `spec/api/session_help.json`; nemo lists those it
implements, each with its own description (SRV-API-003).

### CLI-API-002: api call arguments
Verification: conformance
`api call METHOD [ARGS]` takes ARGS as a JSON object given inline, as `@PATH` (read from a file) or as `-`
(read from stdin); anything else that is not a JSON object is a usage error (exit 2), checked before
connecting. With `-s`, the session is resolved and attached first, and `session_id` is added to ARGS when
ARGS has none (a value already there is sent as it is). Without `-s`, a string `session_id` at the top of
ARGS is attached first; one that does not start with `session:` is a usage error. A method error reads
`stream response "control-N" failed: …`, where N counts the connection's requests. The result is
indented when stdout is a terminal and one compact line otherwise. `block call` takes ARGS the same way.

### CLI-CLIENT-001: client ls
Verification: conformance
`client ls` prints `LABEL CLIENT KIND PRINCIPAL AGE ID`: the label or nothing, `NAME VERSION`,
`info.kind`, `DISPLAY over TRANSPORT` with ` (you)` on the calling connection (` (connection lost)` for a
client whose `connection_state` is `lost`), `AGE ago`, and the short
ID (`--short=false` prints full IDs). Clients of kind `cli` are left out unless `--all` is given. `-q`
prints only full IDs, one per line, of the clients the table would show. `-s SESSION` narrows the list to clients of that session, without attaching this one. `--json` prints the `client.list` reply unfiltered.

### CLI-CLIENT-002: client inspect
Verification: conformance
`client inspect [CLIENT]` resolves CLIENT (an ID, a label or an ID suffix of at least 4 hex digits) with
`target.resolve` kind `client` and prints aligned `label:` (or `-`), `client:`, `kind:`, `platform:`,
`principal:` (marked ` (connection lost)` as in `client ls`), `connected:` (`AGE ago`), `state:`, `sessions:` (short IDs joined by `, `, or `-`) and `id:`
lines. Without CLIENT, `-C` (or `NEMO_CLIENT`/`REX_CLIENT`) names the client; with neither, the single connected client of kind `app` is
used, and with none the error says so (exit 3). `--json` prints the `client.inspect` reply.

### CLI-CONN-001: No server
Verification: conformance
When no server answers at a Unix socket, the error names the socket and exits 4. For a socket that is not
the default one, it explains that nemo starts a server by itself only for the default socket, names the
directory that socket lives in, and gives the `nemo server run --listen PATH` command that would serve
the named one. For the default socket with `--autostart=false`, it says that starting a server was turned
off. Every command that talks to a server starts the default one when it is missing and `--autostart` allows
(as observed: `kill`, `block close`, `send`, `wait`, `events`, `api list`, `whoami` and the rest alike), and
fails with exit 4 otherwise. Only `server status` and `server stop` never start one: `server stop` with no
server running fails with exit 1.

### CLI-CONN-003: Socket paths that are too long
Verification: unit, conformance
Source: nemo-specific. A Unix socket path longer than the system allows (103 bytes on macOS and the BSDs,
107 on Linux: the size of `sun_path` less its NUL) can neither be listened on nor connected to. The
reference, given one for its default socket, retries until its timeout and then reports `connect:
invalid argument` (seen when a CI runner's long temporary directory was the home; no scenario can
lengthen the reference's default path); for another path it gives its no-server message (CLI-CONN-001). nemo never waits, and
names the path, its length and the limit:
- for a path that is not the default socket, the first sentence of the CLI-CONN-001 message comes first
  and this explanation follows it, with exit 4; the `server run --listen` advice is left out, since no
  server could listen there;
- for the default socket, nemo starts no server and exits 4 with the explanation and how to choose a
  shorter path, whatever `--autostart` says;
- `nemo server run` fails before it creates anything on disk.

### CLI-STUB-001: Commands the reference has not implemented
Verification: conformance
`block new FLAVOR` and `block stream BLOCK [DATA_REF]` are listed but not implemented in the reference:
whatever their arguments, they fail with `command "nemo block new" is not implemented` (or `stream`) and
exit 1. nemo does the same. `session.new_block`, which a working `block new` would call, makes blocks that
live outside any window; nemo has it (TREE-DETACHED-001).
