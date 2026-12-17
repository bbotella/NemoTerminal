# 015: Lua actions and scripts (nemo do)

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated; Lua API names from the pinned docs
snapshot (rex-docs). Builds on 012 (the `rex` table, actions) and 008 (events).

Two places run Lua: **actions** defined in init.lua run inside the server, on behalf of the client that
asked; **scripts** run inside the `nemo do` process, as a client of the server over one connection.

## Actions in the server

### LUA-ACTION-001: client.action for a custom action
Verification: unit, conformance
`client.action {action, args?, session_id?, block_id?, origin?, server?, servers?}` runs the config
action named `action` as `run(ctx, args)`. `args` is always a table (empty when absent); a non-object
`args` fails with `bad_request` `client action request: args is not a JSON object`. The server fills
`ctx` with `session_id`, `block_id` (falling back to the focused block when only a session is named),
`client_id` (the calling connection), `origin` (always `"api"` for API requests) and `server`; any of
these it cannot determine is omitted. The reply is `{"result":R,"client_actions":[…]}`; `result` is left
out when `run` returns nothing, `nil` or `true`. An error raised by `run` fails the request with
`internal`/500 and the error's message: `error(msg, 0)` gives `msg`, other errors `FILE:LINE: msg` with
FILE relative to the config directory.

### LUA-ACTION-002: Other action names
Verification: unit
A name that is not a config action is resolved as follows. `CREATOR.METHOD` with a known block type runs
that block method (`block.method`) on `block_id` or the session's focused block, and answers
`{"result":…,"client_actions":[]}`; it needs `session_id` (`client action request: session_id is
required for block action "NAME"`); an unknown method is `not_found` (`block type "C" has no action or
method named "M"`). Any other dotted name is a client action: `not_found` `the server cannot perform
"NAME" because no block type is named "PREFIX" (client actions are performed by the client)`. An undotted
name is `not_found` `the configuration file defines no action "NAME"`. `server` must name one of
`servers` (`client action request: server "S" is not in servers`).

### LUA-ACTION-003: What an action can do
Verification: unit
Inside `run`: `rex.call` and `rex.session.*`/`rex.client.*`/`rex.block.call` call the API in-process for
the invoking connection, `rex.session.*` filling `session_id` from `ctx` and `rex.client.*` filling
`client_id`; failed calls return `nil, MESSAGE`. `rex.client.queue(name, args?)` adds to
`client_actions`. `rex.invoke(name, args?)` runs another config action with the same context (at most
16 deep) and returns `result` or `nil, err`. `rex.ui.*` return `nil, "no_client"`. An action cannot call
`client.action`, `server.config_reload` or `client.set_script` through `rex.call`; such a call returns
`nil, "METHOD cannot be called from an action; use rex.invoke"` (nemo-choice: they would re-enter the
config).

### LUA-ACTION-004: Time limit
Source: rex-docs
Verification: unit
An action that runs longer than 30 seconds is stopped and fails. Programs it started with
`rex.exec.start` without `detach` are stopped with it. Only the run that ran out of time fails; other
runs going on at the same moment are unaffected (LUA-ACTION-005).

### LUA-ACTION-005: Actions run concurrently
Source: rex-docs
Verification: unit
An action that is waiting does not hold up the others. While one run waits on the server (`rex.call`,
`rex.session.*`, `rex.client.*`, `rex.block.call`), on a program (`rex.exec`, `h:wait`) or on a program's
input pipe (`h:write`), other `client.action` requests for config actions, and actions bound to keys,
start and can finish. Every run keeps its own `ctx`, caller, `client_actions` and `rex.invoke` depth;
they share the config's Lua globals. Lua code itself still runs one piece at a time (nemo-choice: the
config has a single Lua state), so a run that computes without waiting keeps the others waiting until it
waits, ends or reaches its time limit. An error in one run fails only that run.

## nemo do

### LUA-DO-001: Choosing what to run
Verification: conformance
`nemo do ARG [KEY=VALUE…]` runs a script when ARG ends in `.lua`, contains `/`, or is `-` (stdin), or
when `-e CODE` is given (the chunk is named `-e`); otherwise ARG names an action. Flags: `--args
JSON|@FILE|-`, `-s`, `-b`, `--origin` (default `cli`), `-e`, `-a/--action`, `--all`, `--for`,
`--fail-fast`, `--json`.

### LUA-DO-002: Running an action
Verification: conformance
`nemo do NAME` first asks `client.keymap {"server_actions":"all"}`. When NAME is one of the actions, each
`KEY=VALUE` is typed against its schema: a `string` argument keeps the text; otherwise JSON numbers,
booleans, `null`, arrays and objects are decoded and anything else stays text. An unknown argument of a
closed schema exits 2 with `no argument named "K"; the action takes LIST` (LIST as in CFG-CLI-004); an
argument without `=` exits 2 with `argument "A" must be written KEY=VALUE`. The CLI then sends
`client.action {action, args?, origin, session_id?, block_id?}` and prints `result` as compact JSON
(indented with `--json`), or nothing. When the reply queues client actions, they need a client: without
one the CLI exits 1 with `NAME ran, but its client action was not delivered: no client is targeted. Use
-C.` A dotted name the server does not offer is a client action: without an app client it exits 3 with
`client target default not found: no app client is connected`. Any other unknown name exits 1 with
`no action named "NAME" ("nemo actions" shows the available ones)`

### LUA-DO-003: --action
Verification: unit
`nemo do FILE --action NAME [KEY=VALUE…]` loads FILE as a script and afterwards invokes
the `rex.action` it registered under NAME. The server's config plays no part.

## Scripts

### LUA-SCRIPT-001: Running a script
Verification: unit, conformance
The script runs once, top to bottom, in the `nemo do` process with the environment of CFG-LOAD-001 (no
`io.popen`, no `os.execute`). `rex.args` holds the arguments: `KEY=VALUE` typed by how the value is
written (as LUA-DO-002 without a schema), or `--args`. `rex.session_id` is the session of `-s` (or of
`NEMO_BLOCK`/`REX_BLOCK`, `NEMO_SESSION`/`REX_SESSION`); the CLI attaches to it before the script starts.
There is no default session otherwise. `rex.block_id` is the block of `-b` or of `NEMO_BLOCK`/`REX_BLOCK`;
`rex.client_id` is `-C` or `NEMO_CLIENT`/`REX_CLIENT`. The definition functions of CFG-LOAD-003 have no
effect in a script, except `rex.action`, which defines script-local actions.

### LUA-SCRIPT-002: Results and errors
Verification: unit, conformance
A value returned by the top level is printed as compact JSON (LUA-JSON-001), indented with `--json`;
nothing is printed for `nil`. An uncaught error prints `Error: MESSAGE` and exits 1 (a syntax error reads
`CHUNK at LINE:   syntax error` or `CHUNK at EOF:   syntax error`). `rex.stop([code])` terminates the
script immediately, even from inside `pcall`, prints nothing, and exits with `code` (default 0).

### LUA-CALL-001: Calling the server
Verification: unit
`rex.call(method[, args])` sends an arbitrary method by name and adds no fields of its own; a call
without `args` sends no payload. `rex.session.NAME(args)` calls `session.NAME` with `session_id` filled from
the script (or, in a handler, the event's session) unless given. `rex.client.NAME(args)` fills `client_id`.
`rex.block.call(creator, method, args?)` targets the method `CREATOR.METHOD`, sending `{args, session_id?,
block_id?}`. None of these functions raise: on success they give back the decoded result, on failure
`nil` plus a message.

### LUA-CALL-002: Error messages
Verification: unit
In scripts a failed call's message is `stream response "control-N" failed: MESSAGE (status=S code=C)`,
where N numbers the requests of the connection. In actions it is the server's MESSAGE alone.

### LUA-LAYOUT-001: rex.layout
Verification: unit
`rex.layout.block{…}` returns `{block = {…}}` with the given fields (no default flavor);
`rex.layout.horizontal(ratio, a, b)` and `rex.layout.vertical(ratio, a, b)` return
`{split = {direction, ratio, before = a, after = b}}`.

### LUA-JSON-001: Lua and JSON
Verification: unit
Only a table keyed exactly 1..n (n ≥ 1) turns into an array. Every other table, the empty one too, turns
into an object whose keys are strings (number keys written as numbers, `{[2]="x"}` → `{"2":"x"}`) in
sorted order. Integral numbers are written without a fraction. Functions, userdata and cycles cannot be
encoded. JSON `null` becomes `nil`, and nulls inside arrays are dropped.
`rex.json.encode(v[, {indent = true}])` and `rex.json.decode(s)` expose the same conversion.

## Events, waiting and timers

### LUA-EVT-001: rex.on
Verification: unit, conformance
`rex.on(name, fn)` registers `fn(ctx, ev)`; it can only be called while the top level runs. After the top
level, a script with handlers keeps running, prints `listening: N handler(s), session LABEL; Ctrl-C to
stop` (or `every session`) to stderr, and calls handlers one at a time, in arrival order. It ends on
`rex.stop`, when `--for` elapses, when the session it listens to is destroyed, or on Ctrl-C (exit 130).
An error in a handler prints `Error: MESSAGE` to stderr and the script goes on, unless `--fail-fast`,
which ends it with status 1.

### LUA-EVT-002: Event names and shapes
Verification: unit
A session event answers to its type (`block_created`); a block event answers to `block_event`,
`CREATOR.NAME` and, for terminals, `terminal.NAME`; a server event answers to its type. `ev` holds the
event's own fields, plus `payload` (those fields again), `type`, `source` (`"session"` or `"server"`) and,
for session events, `session_id`. Block events add `block_id`, `creator_name` and `name`, with `type`
`block_event` and the block's own fields at the top. `ctx` holds `session_id` and, for block events,
`block_id`. Names are never validated.

### LUA-EVT-003: Scope
Verification: unit
With a session (and without `--all`) a script hears that session's events only. With `--all`, or
without a session, it hears every session and server events. Either way, when it first registers a
handler or waits, it subscribes with `session.attach_all {"event_scope":"all"}` and then, as observed,
attaches with `session.attach`: to every session the reply lists, and to each session created while it
listens, or, with a session and without `--all`, to that session again. When the server lacks
`session.attach_all`, it attaches to each session `session.list` names (nemo-choice fallback).

### LUA-WAIT-001: rex.wait
Verification: unit
`rex.wait(name[, filter][, timeout])` blocks until an event with that name arrives and returns `ev, ctx`,
or `nil, "timeout"` after `timeout` seconds (no timeout: forever). `filter` is either a table whose fields
the event must equal, or a function `filter(ev, ctx)`. Events that arrive meanwhile are kept for the
handlers. `rex.sleep(seconds)` blocks the same way without consuming events.

### LUA-TIMER-001: Timers
Verification: unit
`rex.after(seconds, fn)` runs `fn(ctx)` once, `rex.every(seconds, fn)` repeatedly (`seconds` > 0), with
`ctx.origin = "timer"` and the script's own session. Both return a timer with `t:cancel()` and
`t:active()`. Ticks missed while Lua was busy are coalesced. A script with only timers prints
`running: N timer(s); Ctrl-C to stop` and ends when none is active. More than 1,024 live timers end the
script with status 1, uncatchably. A timer error is reported like a handler error.

## Running programs

### LUA-EXEC-001: rex.exec
Verification: unit
`rex.exec(argv[, opts])` launches a program itself (no shell; `PATH` is searched), waits for it, and
gives back `{code, signal?, stdout, stderr, timed_out?, ok}`: `code` is -1 when a signal ended it, `ok`
is true for code 0 without a timeout. Options: `cwd`, `env` (`false` removes a variable), `clear_env`,
`stdin` (text), `timeout` (seconds; then SIGTERM, and SIGKILL 2 s later), `stdout`/`stderr` (`false`
discards). When the program cannot start it returns `nil, "ARGV0: REASON"`. A non-zero exit is not an
error.

### LUA-EXEC-002: rex.exec.start
Verification: unit
`rex.exec.start(argv[, opts])` launches a program without waiting and hands back `{pid}` with
`h:wait([seconds])` (result, or `nil, "timeout"`), `h:write(data)` (needs `stdin = true`),
`h:close_stdin()`, `h:kill([signal])` and `h:running()`. `stdout`/`stderr` may be functions that receive
output chunks on the script's thread. Without `detach = true`, the program is stopped as soon as
whichever piece of the script launched it (top level, handler, timer or action) has returned.

### LUA-EXEC-003: rex.exec.session
Verification: unit
Not implemented: it returns `nil` and an explanation (DEV-013). The reference documents it, but Rex 1.0.1
has no `rex.exec.session` at all (`rex.exec` holds only `start`; observed), so there is nothing to compare
against yet.

### LUA-SEC-001: Security
Source: rex-docs, nemo-choice
Verification: unit
Scripts run with the CLI user's rights in the CLI process; config actions run in the server process. Lua
cannot spawn a shell through the standard library (`io.popen` and `os.execute` raise); programs run only
through `rex.exec`, with an argv and no shell. nemo's Lua opens no network connections of its own; all API
traffic goes over the control connection.

### LUA-SEC-002: Guards in the server's Lua state
Source: nemo-choice
Verification: unit
In the config state, which lives in the server, `os.exit` and `os.setenv` raise an error instead of ending the
server or changing the environment later panes inherit. In every state, `string.rep` refuses a result larger
than 64 MiB. Scripts run by `nemo do` keep `os.exit`.

## Changelog
- 2026-12-17: LUA-ACTION-005, config actions run concurrently; LUA-ACTION-004 no longer serialises runs (closes DEV-014).
- 2026-12-17: first draft from black-box observation of Rex 1.0.1.
