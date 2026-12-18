# 012: the config file (init.lua)

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated; Lua API names from the pinned docs
snapshot (rex-docs). Scope: what a headless phase-0 server and CLI can do. As in the reference, the server
keeps no key state: it serves the merged keymap to clients (`client.keymap`) and runs the functions bound
to a key that a client sends to `client.key`. Waiting for the rest of a sequence and tracking modes is the
client's job; `nemo attach` is that client in phase 0 (KEY-MATCH-*, 013). Actions that only an app can
perform fail as they do on a reference server with no app connected.

Scripts run with `nemo do` share the same `rex` table; their extra functions are in
`../015-lua-scripts/spec.md`.

## Loading

### CFG-FILE-001: Location and start-up
Source: rex-observed, nemo-choice (path)
Verification: unit
The server reads one Lua file. Its path is `--config PATH`, else `NEMO_CONFIG`, else `REX_CONFIG`, else
`$XDG_CONFIG_HOME/nemo/init.lua`, else `~/.config/nemo/init.lua` (nemo-choice: the directory is named
after nemo so that it never reads the user's Rex file by accident). The server reads the file once while
it starts. A missing file is an empty config (`exists: false`), not an error. The file is never watched.

### CFG-LOAD-001: Environment
Source: rex-docs, rex-observed
Verification: unit
The file runs top to bottom in a Lua 5.1 state with the full standard library, except that `io.popen` and
`os.execute` raise an error that points to `rex.exec`. nemo's API lives in one global table `rex`; the
same table is also reachable as `nemo` (nemo-extension). `print` writes to the server's standard output.
`require("name")` loads `name.lua` (or `name/init.lua`) from the directory of the file.

### CFG-LOAD-002: Errors and diagnostics
Verification: unit
When a call into `rex` is malformed, only that call is dropped, a diagnostic notes it, and loading
carries on. The exceptions are the mistakes of KEY-BIND-003, which raise a Lua error. A Lua error (a syntax error, or an error the file raises) stops the load; it is recorded as an
error diagnostic and the load counts as failed. A diagnostic has a `severity` (`error` or `warning`),
a `message`, and usually a `source` `FILE:LINE`, where FILE is relative to the config directory
(`keys.lua:2` for a required file). Some also carry `mode`, `action` or `key`. In text output each one is
written `SEVERITY SOURCE: MESSAGE`, or `SEVERITY: MESSAGE` without a source.

### CFG-LOAD-003: What works while the file loads
Verification: unit
While the file loads there is no client in scope. API calls (`rex.session.*`, `rex.client.*`,
`rex.call`, `rex.block.call`) return `nil` and the message `the configuration file cannot call
METHOD here: there is no client in scope`, and record a warning `FN: MESSAGE`. `rex.on` handlers are
counted and reported with one warning at the end; they never run. `rex.invoke` warns and returns
`nil, err`. `rex.log` does nothing. The script-only names (`rex.wait`, `rex.sleep`, `rex.stop`,
`rex.after`, `rex.every`, `rex.args`, `rex.client_id`, `rex.block_id`, `rex.session_id`) are `nil`.
`rex.exec`, `rex.layout.*`, `rex.json.*` and `rex.match.*` work as in scripts.

### CFG-LOAD-004: After the file loads
Verification: unit
The definition functions (`rex.bind`, `rex.unbind`, `rex.bindings`, `rex.mode`, `rex.modes`, `rex.action`,
`rex.host`, `rex.set`) raise an error when called later, from an action. `rex.set` raises
`rex.set: settings can only be set while the file loads`.

## Keys

### KEY-NOTATION-001: Key notation
Verification: unit
A key is `MOD+MOD+KEY`, case-insensitive. Modifiers and their aliases: `ctrl` (`control`), `alt`
(`opt`, `option`), `shift`, `cmd` (`command`, `super`, `meta`, `win`). The canonical form lists them in the
order ctrl, alt, shift, cmd, each once, and lower-cases the key (`Cmd+Shift+D` → `shift+cmd+d`). A key is
one printable ASCII character (`+` as in `cmd++`, `>` as in `ctrl+>`), or one of `enter escape esc tab space`
`backspace delete insert left right up down home end pageup pagedown f1`…`f35`, or a physical key `[Code]`
with a W3C `KeyboardEvent.code` name, kept as written (`ctrl+[KeyA]`). Errors: `unknown key "NAME"` (also
for an unknown modifier), `unknown physical key "[NAME]"`, `invalid key binding "KEY"` (an empty part, as
in `cmd+`).

### KEY-NOTATION-002: Key names the reference refuses or renames
Verification: unit
Source: rex-observed. A single character that needs shift on a US layout (`! @ # $ % ^ & * ( ) _ { } | : " < ? ~`)
is not a key name and is refused with `unknown key "C"`: the key is written with its unshifted name and
`shift+` (so `shift+5`, not `%`). `+` and `>` are accepted. The names `plus`, `bracketleft`,
`bracketright`, `page_up` and `page_down` are accepted as `+`, `[`, `]`, `pageup` and `pagedown`. An
unknown key is quoted as written, case kept.

### KEY-SEQ-001: Sequences
Verification: unit
Keys joined by `>`, with optional spaces around it, form a sequence of any length (`ctrl+x>ctrl+k>s`).
An empty element fails with `key sequence "KEY" has an empty key`. Listings show a sequence's keys
separated by spaces (`ctrl+b c`).

### KEY-SEQ-002: Prefix conflicts
Verification: unit
A key that is also the start of a sequence bound above it in the stack can never fire on its own. The
keymap reports a warning for it naming both bindings: `"KEY" (SOURCE) cannot fire, because key sequence
"SEQ" is bound above it (SOURCE)`.

### KEY-MODE-001: Modes
Verification: unit
`mode/KEY` binds KEY in a mode. Mode names contain only lowercase letters, digits, `_` and `-`
(`mode name "X" has a character outside a-z, 0-9, "_" and "-"`). A mode exists once
anything is bound, unbound or declared in it. `rex.mode(name, { exclusive = BOOL })` creates the mode if
needed; `exclusive` is the one option it has. Inside a mode only action names can be bound, so binding a
function there is an error.

### KEY-BIND-001: rex.bind
Verification: unit
`rex.bind(key, action[, args])` adds a binding; `action` names an action or is a Lua function, `args` an
optional table. A number given as the key is read as its string form. Errors, each dropping the call:
`rex.bind: expected a string, got TYPE` (key), `rex.bind: expected an action name or function, got
TYPE`, `rex.bind: expected a table, got TYPE` (args), then the key's own parse errors and the mode
function error of KEY-MODE-001. The checks run in that order, with those of KEY-BIND-003 between the
argument type and the key. Binding a key again stacks the new binding on top; the newest wins.

### KEY-BIND-002: Function bindings
Verification: unit
Clients see a key whose binding is a Lua function as the action `client.key.forward`; performing it
hands the key back to the server (`client.key`). Function bindings are never listed as actions.

### KEY-BIND-003: Mistakes that stop the file
Verification: unit, conformance
Two `rex.bind` mistakes raise a Lua error instead of being noted: an empty action name (`action name is
required`, checked before the argument table's type) and an argument table with no JSON form
(`binding arguments: PROBLEM`). PROBLEM is `cannot encode Lua TYPE as JSON` for a function, thread or
userdata value, `cannot encode infinity or NaN as JSON`, `cannot encode a table that contains itself`,
or `cannot encode Lua table key TYPE as JSON object key` for a key that is neither a string nor a
number, at any depth. Unless the file catches it with `pcall`, the error stops the file, so the load
fails (CFG-LOAD-002) and a reload keeps the previous keymap (CFG-RELOAD-001). `rex.unbind(key, "")`
raises `action name is required` the same way. These are the only per-call mistakes that keep the
previous keymap; any other mistake costs only that one call, and the remainder of the file still takes effect.

### KEY-UNBIND-001: rex.unbind
Verification: unit
`rex.unbind(key)` removes every binding of KEY made so far by the file and records a removal that also
hides the client's own default bindings for KEY. `rex.unbind(key, action)` removes only bindings of
KEY to ACTION. `rex.unbind(binding)`, with a table from `rex.bindings`, removes exactly that binding.
Given `"mode/key"`, `rex.unbind` additionally blocks KEY inside that mode. The table form
`rex.unbind{ mode = NAME }` deletes the mode outright, together with every binding, blocked key and
option it had, and records a removal that hides the client's own default bindings in that mode; it
never warns when nothing matched. Unbinding a key never touches sequences that start with it, and a global unbind never
touches modes. The result is the number of the file's bindings removed.

### KEY-UNBIND-002: rex.unbind errors
Verification: unit, conformance
A key may be a string, or a number read as its string form; anything else is `rex.unbind: expected a
string, got TYPE`. A table that is not one from `rex.bindings` must hold a non-empty string `mode` and no
`key`: otherwise the call is dropped with `rex.unbind: expected { mode = name } or a binding from
rex.bindings` (no or empty `mode`), the same message followed by `, but the table has the field "key"`,
`rex.unbind: field "mode" must be a string, got TYPE`, or `rex.unbind: ` and the mode name error of
KEY-MODE-001. A second argument other than nil, a string or a function is `rex.unbind: expected an action
name or function, got TYPE`, checked after the key parses. All of these drop only the call.

### KEY-MODE-002: rex.mode errors
Verification: unit, conformance
`rex.mode(name[, options])` drops the call, declaring nothing, with `rex.mode: expected a string, got
TYPE` (name), `rex.mode: a mode needs a name` (empty), `rex.mode: ` and the mode name error,
`rex.mode: expected a table, got TYPE` (options), `rex.mode: option names must be strings, got TYPE`, or
`rex.mode: option "exclusive" must be a boolean, got TYPE`. When the options are valid, every other
option gets its own warning, by name, `rex.mode: option "NAME" is not supported by this version of Rex and
was ignored`. Declaring a mode again replaces its options (an absent `exclusive` is false) and warns
`mode "NAME" is already declared at SOURCE, so this declaration replaces its options`, where SOURCE is the
absolute `FILE:LINE` of the earlier declaration and the diagnostic carries `mode`.

### KEY-INTRO-001: rex.bindings and rex.modes
Verification: unit
`rex.bindings([filter])` lists the bindings in force, in creation order, as tables `{key, mode, action
or fn, args, source}` (`source` is the absolute `FILE:LINE`); `filter` may hold `key`, `mode` and
`action`. `rex.modes()` lists `{name, exclusive, source}`.

## Key presses

### KEY-FN-001: client.key runs function bindings
Verification: unit, conformance
`client.key {session_id, key, block_id?, prefix?}` offers a press or repeat to the config's functions bound
outside modes to exactly the keys of `prefix` followed by `key`: with no prefix (or an empty one) only to
functions bound to that single key, with a prefix only to functions bound to that whole sequence. Each such
function runs, the newest binding first, until one returns exactly `true` (any other value, `1` or
`"yes"` included, does not count). Then the reply is `{"handled":true}` and the key goes nowhere.
Otherwise the reply is `{"handled":false}` and `key`, never the keys of `prefix`, is encoded for the
block (TERM-KEY-001). Releases reach no function. A key's function binding still runs when a binding to
an action sits above it on the same key: the server only knows functions. `prefix` elements are written
in key notation and canonicalised (`Ctrl+B` is `ctrl+b`).

### KEY-FN-002: What a function binding receives
Verification: unit
Source: rex-observed (the docs also name `ctx.origin` and `ctx.client_id`; Rex 1.0.1 sets neither)
A function is called as `fn(ctx, ev)`. `ctx` holds `session_id` and `block_id`, the block the key would
go to. `ev` holds `type = "key"`, `source = "input"`, `session_id`, `block_id`, the key object's own
fields (`key`, `mods`, `consumed_mods`, `text`, `unshifted_codepoint`, `composing`, `action`) both
directly and as the table `payload`, `keybinding` (the key's layout spelling, with modifiers),
`physical_keybinding` (the position spelling, `ctrl+[KeyG]`) and, for a sequence, `prefix`, the list of
the earlier keys. Modifiers are written `shift+ctrl+alt+super`, whatever order the request used.

### KEY-FN-003: Failing functions
Verification: unit
A function that raises an error, or still runs after 5 s, fails the request with `internal`
`dispatching client key to the configuration file: MESSAGE`; the key does not reach the block. A function
cannot call `client.key` itself (it would wait for its own request).

### KEY-FN-004: Requests that fail
Verification: unit
An unknown session fails with `session_not_found`; a connection not attached to the session fails with
`conflict` (`stream is not attached to session ID`); a `prefix` element that is not a key fails with
`bad_request` `client key request: prefix[N] "ELEMENT": PROBLEM`. With no `block_id`, the key is delivered to the
session's focused block, read once before any function runs; with no focused block a key that no function
takes goes nowhere and the reply is `{"handled":false}`. A `block_id` outside the session fails with
`not_found` only if no function claims the key.

### KEY-MATCH-001: Matching a key event
Verification: unit
A key event matches a binding key when any of its spellings equals it: the layout spelling (from
`unshifted_codepoint`, or from the key code when that is 0), the key code's own name (`esc` and `escape`
both name the Escape key), the position spelling (`[KeyA]`, `[ArrowUp]`, `[F5]`, from the key code), each
with the event's modifiers in canonical order, and, for a shifted symbol, the symbol itself (`%` for
`shift+5`). `shift+a` and `a` are different keys.

### KEY-MATCH-002: Sequences on the client
Verification: unit
Source: rex-docs (the client side; the server keeps no key state)
A client looks up a pressed key in the bindings, top of each stack first, skipping bindings to actions it
cannot perform. If the first one left is a single key, it performs it; if it is a sequence, the client holds on for another key. Each next key is looked up among the sequences that continue the keys pressed so
far, the same way: a whole sequence performs, a longer one waits again. When nothing continues the
sequence, the sequence ends and the key goes to the block as typed (nemo-choice; the earlier keys never
do); Escape instead only ends the sequence. A function binding (`client.key.forward`)
is performed with a `client.key` request for the final key, whose `prefix` holds the keys before it. There is no
time limit while a sequence waits.

### KEY-MATCH-003: Modes on the client
Verification: unit
Source: rex-docs
The client keeps a stack of active modes. `client.mode.enter {name, once?}` pushes a mode,
`client.mode.exit` pops the newest, `client.mode.exit_all` empties the stack. A key is looked up in the
newest mode first: a key blocked there is ignored; a binding there is used; otherwise Escape leaves that
mode, an exclusive mode ignores the key, and a mode that is not exclusive lets the next older mode, and
finally the bindings outside modes, have it. A mode entered with `once` is left after one of its own
bindings performs. Sequences in a mode continue in that mode.

## Actions and settings

### CFG-ACTION-001: rex.action
Verification: unit
`rex.action{ name, title, run, description?, category?, keywords?, args?, repeats? }` defines a custom
action. `name` holds only lowercase letters, digits and `_`; a dotted name is refused
(`rex.action: action name "N": a dotted name belongs to a client or a block type`). Leaving out
`name`, `title` or `run` is an error (`rex.action: field "F" is required`). `category` defaults to
`Actions`. Defining a name again replaces the earlier action with a warning `action "N" is already
defined at SOURCE, so this definition replaces it`.

### CFG-ACTION-002: Argument declarations
Verification: unit
`args` is either a JSON Schema (recognised by its `type` key and taken unchanged) or a table mapping each
argument to a type: `string`, `number`, `integer`, `boolean`, `object`, `array` or `any`, with a trailing
`?` for optional ones. The short form becomes
`{"type":"object","properties":{…},"required":[…sorted], "additionalProperties":false}`. Without `args`
an action takes any arguments.

### CFG-SET-001: rex.set
Verification: unit
`rex.set(key, value)` sets a dotted setting while the file loads. The keys nemo knows are
`resume.defaults`, `resume.trust` and everything below `resume.trust.`, which feature 010 reads
(RESUME-RULE-060), `terminal.program` and `terminal.program_version` (CFG-SET-003), and `limits.sessions`, `limits.windows`
and `limits.panes` (CFG-SET-004), and `terminal.engine` (CFG-SET-005). Any other key is a warning: `rex.set: this version of Rex does not know the setting
"KEY", so this line has no effect`.

### CFG-SET-002: Setting shapes
Verification: unit
Source: rex-observed (the reference's messages are worded differently). `rex.set` refuses with an
error, and records nothing, a `nil` value for any known key, a `resume.defaults` that is not a boolean,
a `resume.trust` that is not a table, and a `resume.trust.NAME` that is neither a table nor `false`.
It also refuses a key that reaches below a value the earlier lines left that is not a table, such as
`resume.trust.a.dir.x` after `dir` was set to a word, or `resume.trust.a.flags.-x` after `flags = false`
(RESUME-RULE-060 says how keys reach into a rule). The rest of a rule is checked by feature 010, which
leaves out a faulty rule with a warning.

### CFG-SET-003: Terminal identity settings
Verification: unit
Source: nemo-choice
`terminal.program` and `terminal.program_version` set what panes get in `TERM_PROGRAM` and
`TERM_PROGRAM_VERSION` (TERM-ENV-003). Each takes a string of 1 to 64 printable characters without
`=`, or `false` for none; anything else is an error and records nothing. The last line setting a key
wins. `config check` lists them among the settings, and the resume rules do not see them.

### CFG-SET-004: Tree limits
Verification: unit
Source: nemo-choice (DEV-053)
`limits.sessions`, `limits.windows` and `limits.panes` replace the tree's limits (TREE-CAP-001..003), 64 each
by default: the sessions of the server, the windows of a session, the panes of a window. Each takes a whole
number from 1 to 100000; anything else is an error and records nothing. The last line setting a key wins.
The limits in force are those of the configuration the server last read successfully, checked whenever
something would be added; lowering one closes nothing, it only refuses more.

### CFG-SET-005: Terminal engine
Verification: unit
Source: nemo-choice (DEV-054)
`terminal.engine` names the terminal engine new panes use (TERM-VT-001): `"cvt"`, nemo's Go engine,
which every build has, or `"libghostty-vt"`, which only builds with the `ghostty` tag have
(spec/architecture/libghostty-vt.md). Without the setting a pane gets the build's default: libghostty-vt
in a build that has it, cvt otherwise. Any other value is an error, and so is an engine the running build
lacks; either records nothing, and panes get the default. The configuration the
server last read successfully applies when a pane starts, and a pane keeps its engine for its life, so
changing the setting affects only panes started afterwards. Until they are closed, the libghostty-vt engine
has the known gaps listed in spec/architecture/libghostty-vt.md ("Test results"), and its scrollback
keeps the bounds TERM-VT-001 sets for that engine: at 80 columns, about 96,000 rows in 64 MiB.

## The server

### CFG-RELOAD-001: Generations and failed loads
Verification: unit
The server counts each read of the file, failed or not, as a generation, starting at 1 for the read at
start. After a failed read it keeps serving the bindings, modes and actions of the last read that
succeeded (none if no read has succeeded), while the diagnostics, `hash` and `exists` describe the last
read. `hash` is the SHA-256 of the file's bytes, in hex.

### CFG-RELOAD-002: server.config_reload
Verification: unit, conformance
`server.config_reload` reads the file again and answers `{"generation":N,"diagnostics":[…]}`. Before
answering, every control connection receives the server event `keymap_changed` with `{generation, hash}`.

### CFG-STATUS-001: Status
Verification: unit
`server.status` reports `config: {generation, hash}` of the last read.

### CFG-KEYMAP-001: client.keymap
Verification: unit, conformance
`client.keymap` answers `bindings` (each `{keys, action, args?, source, mode?}`, the top of each stack
first), `diagnostics` (the last read's, then the keymap's own), `actions` (the config's actions with
`kind: "lua"`, then the block actions nemo implements with `kind: "block"` as in CFG-KEYMAP-004; left out
when `server_actions` is `"none"`), `modes` (`{name, exclusive, blocked?}`, by name) and `config`
(`{path, exists, generation, instance_id, hash}`).

### CFG-KEYMAP-004: Block actions
Verification: unit, conformance
Source: rex-observed. The block actions in `client.keymap` are those of the terminal block methods nemo
answers, sorted by full name (`com.superlogical.terminal.METHOD`). A method that offers actions of its own
(TREE-M-BLOCKS-002: `clear` and `reset`) appears through them, as `{name, kind: "block", title,
description, category, keywords}` with the action's complete name and no `args`. Every other method is
`{name, kind: "block", description, args}`, where `args` is the method's argument schema from
`spec/api/blocks/` (an object schema with `additionalProperties: false`, with `properties` and `required`
when it has arguments), its keywords written in the order `type`, `items`, `properties`, `required`,
`additionalProperties`, `minimum`, `maximum`. Titles and categories are the reference's; descriptions and
keywords are nemo's own words, and the argument schemas carry no descriptions. Bindings to block actions
are checked against these schemas (CFG-KEYMAP-003).


### CFG-KEYMAP-005: Unreadable request body

When the body given with `nemo keymap --request FILE` does not decode as JSON (an empty file included),
the CLI MUST print `Error: decoding the request: FILE is not valid JSON`, with FILE as given, and exit 1
without contacting a server.

### CFG-KEYMAP-002: Merging a client's keymap
Verification: unit
A request may carry the client's `defaults` and `overrides` (named layers of bindings and removals). The
stack is, from bottom to top: defaults, the config file, overrides. Removals of a layer hide the matching
bindings of the layers below it. Bindings from a layer have that layer's name as `source`.

### CFG-KEYMAP-003: Keymap warnings
Verification: unit
The keymap warns about: a config removal that matches nothing below it (`nothing is bound to "KEY"`, or
`"ACTION" is not bound to "KEY"`); a declared mode in which nothing is bound (`mode "M" is declared but
nothing is bound in it`); and, only when the request lists the client's `actions`, a binding whose action
neither the client nor the server offers (`unknown action "A"`) or whose arguments do not fit the action's
schema (`arguments for "A": PROBLEM`).

### CFG-PERFORM-001: Asking a client to perform an action
Verification: conformance
`client.perform {client_id, action, args?, origin?, session_id?, block_id?, timeout_ms?}` asks another client
(or the caller itself) to run one of its own actions. `client_id` and `action` are required (`client_id is
required`, `action is required`); a malformed client ID, session ID or block ID is `bad_request` with the
`netapi:` wording; a negative `timeout_ms` is `bad_request` (`timeout_ms must not be negative`). An unknown
client is `not_found` (`client CLIENT_ID not found`); a lost one is `client_unavailable` with status 409
(`NAME is waiting to reconnect`). A client names itself in messages by its label in quotes, else by its name
and version. The `actions` a client sends in `client.keymap` are kept: `client.inspect` reports them, and
once a client has sent a non-empty list an action outside it is `not_supported` with status 400 (`NAME does not
offer "ACTION"`) and arguments that do not fit the action's schema are `bad_request` (`arguments for
"ACTION": PROBLEM`). Without a list, any action is passed on. `origin`, `session_id` and `block_id` are passed
through unchecked beyond their form.

### CFG-PERFORM-002: The target's line
Verification: conformance
A target is sent its calls singly, oldest first; at most 16 may wait behind the one it
was sent, and another is `client_unavailable` with status 409 (`NAME is busy: 16 requests are already
waiting`). The one at the front is sent to the target as `client_perform_requested` with `call_id`,
`action`, and `args`, `origin`, `session_id`, `block_id` when given, and the `requester` (`client_id`,
`info`). Call IDs are decimal counters of the target, starting at 1. The timeout (default 10 s, at most
30 s; 0 means the default) runs from when the call is sent; when it ends the requester gets `timeout`
(`NAME did not answer within DURATION`) and the next call is sent. The requester's connection goes on with
its other requests while it waits for the answer, and so does a connection whose `client.key` or
`client.action` runs Lua that performs on that same client (SRV-DISPATCH-002).

### CFG-PERFORM-003: Answering with client.reply
Verification: conformance
`client.reply {call_id, result?, error?}` answers the call at the front of the caller's own line.
`call_id` is required (`client reply request: call_id is required`). A call ID that is not waiting for this
client's answer, including one already answered or timed out, is `not_found` (`no call "ID" is waiting for
a reply: it was never made, was already answered, or timed out`). Exactly one of `result` (null counts) and
`error` must be set, else `bad_request` (`the reply to call "ID" must set exactly one of result and
error`). A result answers the requester `{result?, performed_by}`, with `result` left out when null. An
error answers it with the error's code (`internal` when empty) and message (cut to 4096 bytes, marked with
`…`); `refused` has status 403, `not_supported` 400, others their usual status. When the target goes away,
every call in its line fails with `client_unavailable` status 409 (`NAME lost its connection before it
answered`); the reference words this differently, from its transport's error, for a call that was already
sent while others waited behind it.

### CFG-PERFORM-004: client_performed
Verification: conformance
Each finished call is reported to the connections that follow the server with `session.attach_all` scope
`all` as `client_performed {client_id, action, requester, outcome, error?}`: outcome `performed`; `refused`
for the errors `refused`, `not_supported` and `bad_request`; `timeout`; or `failed` for any other error;
with the error's code and message. A call refused for the target's declared actions is reported too; a
request that fails before a target is found, or for its own form, is not.

### CFG-SCRIPT-001: client.set_script
Verification: unit
`client.set_script {scripts:[{name?, source}]}` loads each script like a config file and answers
`{"bindings":[KEY…]}` with the keys the scripts bind to functions (left out when none) and any
diagnostics. A Lua error fails the request with `bad_request` `client script request: NAME: ERROR`.

## The CLI

### CFG-CLI-001: nemo config check
Verification: conformance
`config check [PATH] [--json]` loads the file in the CLI process (default: the path of CFG-FILE-001) and
prints `path:`, `exists:`, `bindings:`, `removals:`, `modes:` and `actions:` lines, then `settings: N`
counting the resulting settings other than trust rules (RESUME-RULE-069), each listed below as
`  KEY = VALUE (SOURCE)` with the value as compact JSON, then the resume rule report (RESUME-RULE-065), then the diagnostics, the
settings' warnings included. When the file failed before its end, a note under `settings:` says that
later settings are missing. It exits 1 with `Error: the configuration has errors` when any diagnostic is
an error. The JSON form has `path`, `exists`, `bindings`, `removals`, `modes`, `actions`, `settings`
(the resulting settings of RESUME-RULE-069), the keys of RESUME-RULE-065 and `diagnostics`.

### CFG-CLI-002: nemo config reload
Verification: conformance
`config reload [--json]` calls `server.config_reload` and prints `generation: N` and the diagnostics (or
the reply as JSON); it exits 1 with `Error: the configuration has errors` when any is an error.

### CFG-CLI-003: nemo keymap
Verification: conformance
`keymap [--request FILE|-] [--json]` sends `client.keymap` with the request (default `{}`) and prints a
`KEY ACTION ARGS SOURCE` table (ARGS as compact JSON or `-`), a blank line and a `MODE EXCLUSIVE BLOCKED`
table when there are modes (BLOCKED lists blocked keys, `, `-separated, or `-`), a blank line, then
`config: PATH (exists: yes|no, generation: N)`, `instance: ID`, `hash: HASH` and the diagnostics. It
exits 1 like `config check`.

### CFG-CLI-004: nemo actions
Verification: conformance
`actions [--json]` lists the server's actions from `client.keymap {"server_actions":"all"}` as a
`NAME TITLE ARGS` table, where ARGS lists required arguments then optional ones with `?`, each group
sorted, or the schema's type when it has no properties, and is empty for an action without `args` (so a
block method reads `object` and the `clear` action `Clear Terminal` with no ARGS). `-C` (client actions) fails: nemo has no app
clients.

## Open questions
- Q2: `blocked` output for sequences in modes (`[["g","g"]]`) is inferred.

## Changelog
- 2026-12-17: first draft from black-box observation of Rex 1.0.1.
- 2026-12-17: setting shapes (CFG-SET-002) and the resume rule report in `config check`.
- 2026-12-17: function bindings run from `client.key` (KEY-FN-001..004); client-side matching of
  sequences and modes (KEY-MATCH-001..003), closing DEV-020.
- 2026-12-17: Q1 settled: the per-call mistakes that stop the file (KEY-BIND-003) are what keep the
  previous keymap, closing DEV-016; `rex.unbind` and `rex.mode` argument errors (KEY-UNBIND-002,
  KEY-MODE-002).
- 2026-12-17: block actions carry the reference's shape and the methods' argument schemas (CFG-KEYMAP-004).
