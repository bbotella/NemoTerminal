# 015: Lua actions and scripts (nemo do)

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated; Lua API names from the pinned docs
snapshot (rex-docs). `rex.exec.session` (LUA-EXEC-003..006) and block handles (LUA-BLOCK-001..004) are
documented but absent from Rex 1.0.1: they are specified from the docs alone and must be re-verified when
the reference ships them. Builds on 012 (the `rex` table, actions) and 008 (events).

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
the invoking connection. As of LUA-SCOPE-001, server configuration callbacks may address other sessions as well, without attaching the invoking client, with `rex.session.*` filling `session_id` from `ctx` and `rex.client.*` filling
`client_id`; failed calls return `nil, MESSAGE`. `rex.client.queue(name, args?)` adds to
`client_actions`. `rex.invoke(name, args?)` runs another config action with the same context (at most
16 deep) and returns `result` or `nil, err`. `rex.ui.*` prompt an available app and return `nil, "no_client"` when none is present. An action cannot call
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
written (as LUA-DO-002 without a schema), or `--args`. `rex.session_id` is the session that `-b`, `-s`
or the pane context resolves to (CLI-CTX-001); the CLI attaches to it before the script starts. There is
no default session otherwise. `rex.block_id` is the block of `-b` or of the pane context;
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

### LUA-CALL-003: Block methods by their full name
Source: rex-observed (Rex 1.0.1)
Verification: unit, conformance
The server answers `CREATOR.METHOD`, where CREATOR is a block type of `spec/api/blocks` and METHOD one of
its methods, with `{session_id, block_id, args?}`: the block's method runs as `block.method` would run it,
so `rex.block.call` reaches the block. A missing `block_id` is `bad_request` (`block_id is required`); a
METHOD the type does not define is `method_not_found` (`method not found: "METHOD"`); a block of another
type is `conflict` (`CREATOR.METHOD is for CREATOR blocks, but block ID is a TYPE block`); unknown blocks
and sessions fail as for `block.method`. A name whose CREATOR is not a block type stays an unknown method.
These names are not listed in `help.all`.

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

## Block handles

Source of this section: rex-docs. Not yet observed: Rex 1.0.1 has no block handles (`rex.block` is a
plain table holding `call`), so these requirements come from the pinned documentation and MUST be
re-verified against the reference once it ships them.

### LUA-BLOCK-001: rex.block
Verification: unit, conformance
`rex.block([target[, creator]])` gives back a handle bound to a single block, which keeps pointing at it whatever
happens to focus or to the block's label. Without `target` it is the current block (a script's
`rex.block_id`, a handler's event block, an action's `ctx.block_id`), in the current session; without one
it raises `rex.block: there is no current block`. A string `target` is resolved a single time, at handle creation, as `-b` resolves it: `target.resolve` with kind `block`, scoped to the current session when there is
one. When it is not resolved the function returns `nil` and `block target "Q" not found` or `block target
"Q" is ambiguous`, followed by `: REASON` when the server gives one. A full block ID (`block:` and a UUID)
always gives a handle; it is resolved without a scope only to learn its session, and keeps the current
session when the server does not know it (nemo-choice). A handle as `target` gives a handle on the same
block (nemo-choice). `creator`, a block type such as `com.superlogical.terminal`, makes every method call
on the handle fail for a block of any other type. Any other `target` or `creator` raises an error.

### LUA-BLOCK-002: Handle fields and methods
Verification: unit, conformance
`b.id` is the block ID and `b.session_id` the session that holds it. `b:NAME(args)` calls the block's
method NAME and `b:call(NAME[, args])` does the same for any name, including `close`, `event` and `call`;
both return what `rex.block.call` returns (the result, or `nil` and a message), `args` defaulting to
`{}`. nemo-choice for the request: `block.method {session_id, block_id, method, args}`, or, on a handle
with a `creator`, `CREATOR.NAME {args, session_id, block_id}` (LUA-CALL-003), which the server refuses for
a block of another type. `b:close([args])` sends `block.close` with the handle's IDs (and any fields of
`args`); `b:event(ev)` sends `block.event {session_id, block_id, event}` and returns `true` once it is
delivered. On a handle with a `creator`, these two first check the block's type with
`session.describe_block` and return `nil` and `block ID is a TYPE block, not a CREATOR block` when it
differs (nemo-choice). Methods must be called with a colon: `b.write{}` raises `b.write: call it with a
colon (b:write(...))`. nemo-choice: a handle is a userdata; assigning a field raises `a block handle cannot
be changed`; `tostring(b)` is the block ID; two handles on the same block are equal (`==`), and a handle
never equals a string.

### LUA-BLOCK-003: A handle stands for its block ID
Verification: unit, conformance
Wherever a call's arguments take a block ID, a handle may be given, at any depth, and is sent as its ID;
the same holds for `rex.json.encode` and for values a script or action returns. When the `block_id` of a
`rex.session.*` or `rex.client.*` call is a handle and no `session_id` is given, the handle supplies the
session in place of the default one. `rex.call` adds nothing. In a `rex.wait` filter table, a
handle matches the block's ID; a filter function has to compare with `b.id`.

### LUA-BLOCK-004: Where rex.block works
Verification: unit, conformance
In a config file while it loads, `rex.block(…)` does nothing and returns `nil` and `the configuration file
cannot look up a block while it loads: there is no client in scope`, reported as a warning at the calling
line. In actions, functions bound to keys and scripts it works. A handle made in one action run may be
kept and used by a later one.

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
Source: rex-docs. Not yet observed: Rex 1.0.1 has no `rex.exec.session` (`rex.exec` holds only `start`),
so this and LUA-EXEC-004..006 are taken from the pinned documentation and MUST be re-verified against the
reference once it ships the function.
Verification: unit, conformance
`rex.exec.session(argv[, opts])` runs `argv` where the session the code works on lives (the script's
session, a handler's event session, or an action's `ctx.session_id`), inside a terminal that the server
creates in that session, waits for it to exit, closes the terminal, and returns a table:
- `code`: the exit status; -1 when a signal ended the command, when it timed out, or when its terminal
  was closed before it exited;
- `output`: the text the terminal shows once the command is done, scrollback first, without colors or
  other attributes, soft-wrapped lines joined and spaces at line ends removed, rows separated by `\n`
  and no newline after the last row (nemo-choice for the last three points). Only what the scrollback
  still holds can be returned, so a long output loses its beginning;
- `timed_out` and `truncated`: booleans, always present (nemo-choice; `rex.exec` leaves `timed_out` out
  when false);
- `ok`: true when `code` is 0 and the command did not time out.
A non-zero status is not an error. The function returns `nil` and a message starting with
`rex.exec.session: ` only if the command was never started: no session, the server refusing to create the
terminal, or a `block` (LUA-EXEC-004) that cannot be asked. A command that cannot be found is reported by
the shell in `output` with `code` 127 (nemo-choice, as TERM-SHELL-001 does for panes). An empty or
missing argv, or an `env` name that is not a shell variable name (`[A-Za-z_][A-Za-z0-9_]*`), raises an
error (nemo-choice).

### LUA-EXEC-004: rex.exec.session options
Source: rex-docs (not yet observed, see LUA-EXEC-003); nemo-choice where stated.
Verification: unit, conformance
- `cwd`: the directory the command starts in; the home directory when neither `cwd` nor `block` is given.
- `block`: a terminal block, as an ID or a handle (LUA-BLOCK-001); the command starts where the
  pane's program currently is. Given both, `cwd` takes precedence. nemo-choice for how that
  directory is found: the directory the pane last reported (`pwd`, a `file://` URL or an absolute path),
  else the current directory of its foreground process, else that of the program the pane started
  (`process`). A string is used as a block ID in the session of LUA-EXEC-003; a handle brings its own
  session for this lookup.
- `env`: variables to set (a value) or remove (`false`), as for `rex.exec`. They are applied after the
  shell's startup files have run, so they win over them.
- `interactive`: `true` also makes the shell read its interactive startup files (TERM-SHELL-001). nemo
  runs the command through `-c`, so prompt hooks run only as far as the shell runs them for a `-c`
  command (nemo-choice; the reference documents that prompt hooks run).
- `timeout`: seconds the command has to exit (positive; default 10). When it passes, the output is read,
  the terminal is closed (which ends the command as TERM-CLOSE-001 describes), and the result has
  `timed_out` true and `code` -1.
- `max_bytes`: a positive number of bytes; `output` is cut to at most that many, never inside a UTF-8
  character, and `truncated` is then true. Without it the whole text is returned.
`PAGER` and `GIT_PAGER` are set to `cat` unless `env` names them (setting or removing them). Other
options are ignored.

### LUA-EXEC-005: How the command runs
Source: rex-docs for the effect (not yet observed, see LUA-EXEC-003); nemo-choice for the mechanism.
Verification: unit, conformance
The command runs in the user's login shell environment: the terminal is created with
`session.new_block` (TREE-DETACHED-001), flavor `com.superlogical.terminal.shell`, label `exec.session`,
`exit.on_completion` false, `ephemeral` true (TREE-DETACHED-003, so it is never saved), `interactive`
from the option, and a `command` that the shell runs after its
login (and, with `interactive`, interactive) startup files, so the command finds programs on the `PATH`
those files set; with a login shell that TERM-SHELL-001 does not hand commands to (the csh family, for
instance), the command starts directly and no startup file is read. That command is `/bin/sh -c SCRIPT nemo-exec` followed by the variable changes
(`NAME=VALUE` or `-NAME`), `--` and argv; SCRIPT applies the changes, then erases the screen and the
scrollback (`CSI H`, `CSI 2 J`, `CSI 3 J`, which TERM-ED-001 erases in place), then replaces itself with
argv (`exec`). Whatever the startup files or prompt hooks printed, a message of the day for instance, is
therefore gone from the terminal before the command prints anything, and is not part of `output`. nemo
then looks at the terminal's `process` until `last_exit` appears (first after 10 ms, then at growing
intervals of at most 100 ms) or the timeout passes, reads the text with `format` (`text`, `trim`, `unwrap`,
paged through `blob_read` when it is long), and closes the terminal with `block.close`. All of these are
ordinary API calls on the caller's connection (in-process for an action), so the function behaves the
same in actions and in scripts, whatever server the script talks to.

### LUA-EXEC-006: The hidden terminal, availability and lifetime
Source: rex-docs (not yet observed, see LUA-EXEC-003); nemo-choice where stated.
Verification: unit, conformance
The terminal is a detached block (TREE-DETACHED-001, TREE-DETACHED-002): it belongs to the session and to
none of its windows, so no client shows it and the session's view and revision do not change. nemo-choice:
it is otherwise not hidden. While it exists, `session.list_blocks` and `block ls` list it with placement
`detached` and label `exec.session`, `target.resolve` can name it, attached clients receive its
`block_created` (and `block_owner_changed` when the caller is an attached client), `process_changed`,
`child_exited` and `block_closed` events, and clients can call its methods, write to it or close it. A
terminal closed under the command ends the call with `code` -1 and empty `output`.
Where it works: in a config file while it loads it does nothing and returns `nil` and a message, reported
as a warning diagnostic at the calling line (`rex.exec.session: the configuration file cannot run a
command in a session while it loads`); in actions, functions bound to keys and scripts it runs. While it
waits, an action lets go of the config's Lua state, so other keys and actions run (LUA-ACTION-005), and a
script keeps running the output callbacks of `rex.exec.start` programs. The action's time limit
(LUA-ACTION-004) still applies: when the action is stopped, or a script is interrupted or stopped, the
terminal is closed, which ends the command.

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
- 2026-12-17: LUA-EXEC-003..006, `rex.exec.session` from the docs (closes DEV-013); LUA-BLOCK-001..004,
  block handles from the docs; LUA-CALL-003, block methods by their full name (observed).
- 2026-12-17: LUA-ACTION-005, config actions run concurrently; LUA-ACTION-004 no longer serialises runs (closes DEV-014).
- 2026-12-17: LUA-EXEC-005, the hidden terminal is marked `ephemeral` (TREE-DETACHED-003) instead of being
  known by its label.
- 2026-12-17: first draft from black-box observation of Rex 1.0.1.
