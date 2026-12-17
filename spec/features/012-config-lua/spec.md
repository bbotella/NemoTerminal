# 012: the config file (init.lua)

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated; Lua API names from the pinned docs
snapshot (rex-docs). Scope: what a headless phase-0 server and CLI can do. There is no app yet, so the
server never matches keys itself: it serves the merged keymap to clients (`client.keymap`), and actions
that only an app can perform fail as they do on a reference server with no app connected.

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
carries on. A Lua error (a syntax error, or an error the file raises) stops the load; it is recorded as an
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
one printable ASCII character (`+` as in `cmd++`, `>` as in `ctrl+>`), or one of `enter escape esc tab space
backspace delete insert left right up down home end pageup pagedown f1`…`f35`, or a physical key `[Code]`
with a W3C `KeyboardEvent.code` name, kept as written (`ctrl+[KeyA]`). Errors: `unknown key "NAME"` (also
for an unknown modifier), `unknown physical key "[NAME]"`, `invalid key binding "KEY"` (an empty part, as
in `cmd+`).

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
optional table. Errors: `rex.bind: expected a string, got TYPE` (key), `rex.bind: expected an action
name or function, got TYPE`, `action name is required` (empty name), `rex.bind: expected a table, got
TYPE` (args). Binding a key again stacks the new binding on top; the newest wins.

### KEY-BIND-002: Function bindings
Verification: unit
Clients see a key whose binding is a Lua function as the action `client.key.forward`; performing it
hands the key back to the server (`client.key`). Function bindings are never listed as actions.

### KEY-UNBIND-001: rex.unbind
Verification: unit
`rex.unbind(key)` removes every binding of KEY made so far by the file and records a removal that also
hides the client's own default bindings for KEY. `rex.unbind(key, action)` removes only bindings of
KEY to ACTION. `rex.unbind(binding)`, with a table from `rex.bindings`, removes exactly that binding.
Given `"mode/key"`, `rex.unbind` additionally blocks KEY inside that mode. The table form
`rex.unbind{ mode = NAME }` deletes the mode outright, together with every binding, blocked key and
option it had. Unbinding a key never touches sequences that start with it, and a global unbind never
touches modes. The result is the number of the file's bindings removed.

### KEY-INTRO-001: rex.bindings and rex.modes
Verification: unit
`rex.bindings([filter])` lists the bindings in force, in creation order, as tables `{key, mode, action
or fn, args, source}` (`source` is the absolute `FILE:LINE`); `filter` may hold `key`, `mode` and
`action`. `rex.modes()` lists `{name, exclusive, source}`.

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
`resume.defaults`, `resume.trust` and everything below `resume.trust.`; feature 010 reads them
(RESUME-RULE-060). Any other key is a warning: `rex.set: this version of Rex does not know the setting
"KEY", so this line has no effect`.

### CFG-SET-002: Setting shapes
Verification: unit
Source: rex-observed (the reference's messages are worded differently). `rex.set` refuses with an
error, and records nothing, a `nil` value for any known key, a `resume.defaults` that is not a boolean,
a `resume.trust` that is not a table, and a `resume.trust.NAME` that is neither a table nor `false`.
The rest of a rule is checked by feature 010, which leaves out a faulty rule with a warning.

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
`kind: "lua"`, then the block actions nemo implements with `kind: "block"`; left out when
`server_actions` is `"none"`), `modes` (`{name, exclusive, blocked?}`, by name) and `config`
(`{path, exists, generation, instance_id, hash}`).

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

### CFG-CLIENT-001: Client methods without an app
Verification: unit
Every well-formed client ID makes `client.perform` fail with `not_found` (`client CLIENT_ID not found`), since
nemo has no app clients that perform actions; a malformed ID is `bad_request`.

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
counting the settings other than trust rules, each listed below as `  KEY = VALUE (SOURCE)` with the
value as compact JSON, then the resume rule report (RESUME-RULE-065), then the diagnostics, the
settings' warnings included. When the file failed before its end, a note under `settings:` says that
later settings are missing. It exits 1 with `Error: the configuration has errors` when any diagnostic is
an error. The JSON form has `path`, `exists`, `bindings`, `removals`, `modes`, `actions`, `settings`
(each `rex.set` call as `{key, value, source}`, DEV-019), the keys of RESUME-RULE-065 and
`diagnostics`.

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
sorted, or the schema's type when it has no properties. `-C` (client actions) fails: nemo has no app
clients.

## Open questions
- Q1: the reference sometimes keeps the previous keymap after a reload whose diagnostics are only
  per-call errors (observed with some invalid `rex.bind` argument tables). nemo applies every load that
  runs to the end. Resolve once the trigger is understood.
- Q2: `blocked` output for sequences in modes (`[["g","g"]]`) is inferred.

## Changelog
- 2026-12-17: first draft from black-box observation of Rex 1.0.1.
- 2026-12-17: setting shapes (CFG-SET-002) and the resume rule report in `config check`.
