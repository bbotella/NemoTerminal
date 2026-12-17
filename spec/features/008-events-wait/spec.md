# 008: events and waiting

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated. Builds on PROTO-EVT-* (event frames and
`seq`) and on TERM-EXIT-001 (`child_exited`).

## Event stream

### EVT-STREAM-001: `events`
Verification: conformance
`events -s SESSION` attaches to the session; with `--json` it writes each event it receives as one line of
compact JSON: the frame's `payload` (`{"type":"session_event","payload":{"session_id",…,"event":{…}}}`, or a
server-level event such as `session_destroyed`), in `seq` order, until the connection ends or the command is
interrupted (exit 130). Without `--json` it writes lines for people (EVT-TEXT-001). Without `-s` it follows
the whole server (EVT-ALL-001).

### EVT-STREAM-002: No gaps
Verification: unit
On one connection, event `seq` values start at 1 and go up by exactly one. A client that sees a gap MUST
treat its view as stale and reattach. nemo never drops events for a slow reader: it queues up to 100,000
unwritten messages (and 64 MiB), and then disconnects the client as SRV-DISPATCH-003 describes
(nemo-choice).

### EVT-TEXT-001: Lines for people
Verification: unit
Without `--json`, `events` writes one line per event: local time `HH:MM:SS`, two spaces, the event type
padded to 30 columns, the object it concerns as `…` plus the last 6 characters of its ID (a session label
in parentheses for `session_label_changed`) padded to 26 columns, then details: `revision N`, `label L`,
`session …S`, `window …W`, `owner …C previous …C reason R` (`none` for a missing client), the client's
display name and `client …C`, or for block events `CREATOR.NAME` followed by the compact JSON payload.
Trailing spaces are trimmed (observed format).

### EVT-ALL-001: Following the whole server
Verification: unit
`session.attach_all {event_scope}` takes `"session"` or `"all"` (anything else: `bad_request`) and returns
`{"sessions":[{session_id,label}]}`. From then on the connection receives `session_created {session}` and
`session_destroyed {session_id}` for every session, and every session's events as if attached to it, except
block events. Scope `"all"` adds block events, `client_joined {client}` and `client_left {client_id}` for
other connections; `client_left` comes after the sessions report the client disconnected. `events`
without `-s` uses scope `"session"`, `events --all` scope `"all"`; in text, `session_created` shows the label
in parentheses and `client_joined` the client's name and version. Lua scripts run with `--all` or without a
session follow the server this way (LUA-EVT-003).

## Waiting

### EVT-WAIT-001: `wait` on a finished program
Verification: conformance
`wait TARGET` resolves TARGET as a block or a window (a window means its focused block), attaches, and
asks `block.method process`. If `last_exit` is set, it exits at once: 0 for success, otherwise the exit
code, writing `Error: exit status N` to stderr.

### EVT-WAIT-002: `wait` on a running program
Verification: conformance
Otherwise it waits for that block's `child_exited` event (or `block_closed`, which counts as 0) and exits
as in EVT-WAIT-001. With `--for DURATION` it gives up after DURATION with exit 1 and
`Error: wait timed out after DURATION: context deadline exceeded`. `--timeout` does not bound the wait.

### EVT-RUN-001: `run`
Verification: conformance
`run [-s S] [--label L] [--keep-open] [--cwd D] [--env K=V] -- CMD…` opens a window running CMD (focused
by default) and prints the new block's ID (`--json` prints the `session.new_window` reply). With `--wait`
it then behaves as EVT-WAIT-002 for that block: exit status N gives exit N and `Error: exit status N`.

## Changelog
- 2026-12-17: first draft from the reference traces.
