# 006: session tree

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated.

## Model
- A **server** holds an ordered list of **sessions**.
- A **session** holds an ordered list of **windows**, an `active_window_id`, a `label` and a `revision`.
- A **window** holds `label`, `focused_block_id`, optional `zoomed_block_id`/`tiled_zoomed_block_id`, and
  `layers`. Phase 0 supports exactly one layer, of kind `tiled`, with bounds `[0,0,1,1]`.
- A **layout** node is either a leaf `{"rect":[x,y,w,h],"block_id":B}` or a split
  `{"rect":R,"split":{"split_id":S,"direction":"horizontal|vertical","ratio":F,"before":NODE,"after":NODE}}`.
  `horizontal` means side by side and `vertical` means one above the other. The before child gets `ratio`
  of the space.
- A **block** has `block_id`, `label`, `creator_name` (`com.superlogical.terminal`), `flavor`
  (`com.superlogical.terminal.shell`) and `host_id`.

### TREE-ID-001: IDs
Verification: unit
IDs MUST be `<kind>:<UUIDv7>` in lowercase hex with dashes, for the kinds `session`, `window`, `layer`,
`block`, `split` and `client`. IDs never change.

### TREE-ID-002: Reading a session_id
Verification: unit, conformance
Source: rex-observed. A request's `session_id` is read in two passes.
1. Before the method is looked up, the server reads `session_id` leniently.
   - If it is a string `session:` followed by a UUID in any form the Go `uuid` package parses (upper case,
     no dashes, braces, `urn:uuid:`) and the UUID is not all zeros, it MUST name a session. If not, the
     answer is `session_not_found` (404, `session SESSION_ID not found`, with the ID in canonical lower
     case).
   - The caller MUST also be attached to it (TREE-ATTACH-001).
   - This holds for every method, unknown methods and `server.*` included. The exceptions are the methods
     listed here, which read `session_id` themselves: `session.attach`, `session.detach`,
     `session.attach_all`, `session.bootstrap`, `client.action`, `client.key`, `client.keymap`,
     `client.list`, `client.perform`, `client.reply`, `client.set_label`, `client.set_script` and
     `client.undo_close`. A method added later is routed unless it is added to this list.
   - Anything else in `session_id` is left to the method.
2. A method that takes a `session_id` then reads it strictly, with `bad_request` (400) for a value it
   cannot read. The messages are:
   - `json: cannot unmarshal KIND into Go value of type string` for a value that is not a string;
   - `session ID must start with "session:": "VALUE"` for a string without the prefix;
   - `invalid session ID UUID: REASON` for a bad UUID, where REASON is the uuid package's
     (`invalid UUID length: N`, `invalid UUID format`).
   Each message has a prefix that depends on the method:
   - The methods scoped to one session that cannot do without it (the list in TREE-ATTACH-001, except
     `session.transfer_window`, `session.move`, `session.destroy` and the `block.*`, `data.connect`,
     `client.key` and `focus_history.reverse` methods) use `netapi: decoding args for "METHOD": `.
     - They add `session_id: ` before the two string messages.
     - They answer an absent, `null` or all-zero ID with that prefix and `session_id is required`.
   - `session.attach`, `session.detach`, `session.destroy`, `session.move`, `session.transfer_window`,
     `block.close`, `block.method`, `block.event`, `data.connect`, `client.list`, `client.perform` and
     `focus_history.reverse` use the same prefix without the field name.
     - An absent ID reads as the zero ID (`session session:00000000-0000-0000-0000-000000000000 not
       found` where a session is needed), except where:
       - `session.detach` answers `decoding session.detach input: session_id is required`;
       - `session.transfer_window` answers `session_id is required`;
       - `block.close` and `block.method` first ask for their block (`block_id or window_id is
         required`, `block_id is required`);
       - `client.list` lists every client, and lists none when the session is unknown.
   - `client.key` and `client.action` use `client key request: decoding client.key input: ` and
     `client action request: decoding client.action input: `.
     - `client.key` then needs a session (`client key request: session_id is required`) and a key (`client
       key request: key is required`) before it looks the session up.
     - `client.action` needs an action (`client action request: action is required`) before anything else.
   - `client.set_script` refuses any `session_id`, `null` included: a script set on a client runs in every
     session the client is attached to.
   - The methods nemo does not implement read `session_id` this way before they answer `not_supported`.
   - Two other fields name a session and are read the same way, with the method's prefix and without the
     field name.
     - `before_session_id` of `session.move` is optional: `null` or the zero ID means none. An unknown one
       is `session_not_found` (404, `before session SESSION_ID not found`).
     - `to_session_id` of `session.transfer_window` is required (`to_session_id is required`) and must
       differ from `session_id` (`to_session_id must identify a different session; use
       session.move_window to reorder windows within a session`). Both are checked before the window is
       looked up.
   - The other methods ignore `session_id`.

### TREE-LABEL-001: Default labels
Verification: diff
A new window's default label is `Window ` followed by the last 8 hex characters of its UUID. A new terminal
block's default label is `shell`. A block created with an explicit `label` uses it.

### TREE-REV-001: Revision
Verification: diff
Every change to a session's view (windows, layout, focus, labels, zoom) MUST increase its `revision` by 1
and emit `session_view_changed {"revision":N}`. Responses that change the view return the new
`revision`.

### TREE-RECT-001: Rect arithmetic
Verification: unit
Child rects MUST be computed in float64 exactly as `before = parent with size*ratio` and
`after = parent offset by size*ratio with size*(1-ratio)`, so that the encoded values match Rex
byte for byte (for example `0.30000000000000004`).

## Methods (phase 0)
For each method, the request and response fields are those in `spec/api/methods/<name>.json`; the events
listed are emitted in this order to attached connections.

### TREE-M-CREATE-001: session.create
Verification: diff
Creates a session with `label` and `initial_windows` (each with a `layout` of one block). Response:
`{"session_id","initial_windows":[{"window_id","block_ids","revision"}]}`. The first window becomes active.

### TREE-M-LAYOUT-001: Checking a layout
Verification: unit, conformance
Source: rex-observed. The layouts of `session.new_window`, `session.new_split` and the `initial_windows`
of `session.create` are checked in full before any block is created.
- **Split direction.** A split whose `direction` is neither `horizontal` nor `vertical`, at any depth, is
  `bad_request` before anything else is checked: `decoding input: unknown split direction "D"`. In
  `session.create` the message is prefixed with `netapi: decoding args for "session.create": `.
- **Shape and flavor.** Each node, depth first and the before side first, must hold exactly one of
  `block` or `split` (`layout must contain exactly one of block or split`). A split's `ratio` is checked
  before its sides, as `session.new_split` checks its own (`split ratio must be greater than 0 and less
  than 1`; `0` means the default). Each block must have a
  `flavor` (`invalid block flavor: flavor is required`); nemo no longer fills one in. Each level of
  nesting adds `layout split before: ` or `layout split after: ` in front of the message. The whole
  message is prefixed with `input: validating: `, or with `initial_windows[N]: ` in `session.create`.
- **Unknown flavor.** A flavor that is not one of the reference's is `not_found` (404) `block flavor not
  found: "F"`; every one of the reference's can be placed (TREE-FLAVOR-001). In `session.create` the error
  names its window (`initial_windows[N]: `), as any failure to build a window does.
- **Options.** Each block's options are decoded when that block is made, after the whole layout has been
  checked, as `session.new_block` decodes them: a terminal's that do not decode fail with `bad_request`
  `creating "com.superlogical.terminal.shell": decoding flavor options: ` and the decoding error, which
  names the field as `ShellOptions.FIELD`.

### TREE-M-LIST-001: session.list
Verification: diff
Returns `{"sessions":[{"session_id","label"}]}` in creation order.

### TREE-M-ATTACH-001: session.attach
Verification: diff
Makes the connection a client of the session. It emits `client_connected {"client_id","principal",
"connected_at"}`, where `connected_at` is RFC 3339 with the local offset and microseconds, and returns
`{"client_id","view":VIEW}`. When the connection closes, `client_disconnected` is emitted.

### TREE-M-VIEW-001: session.view
Verification: diff
Returns the VIEW object: `revision, session_id, label, active_window_id, windows[]`, as described in the
model.

### TREE-M-NEWWIN-001: session.new_window
Verification: diff
Creates a window after the last one. Events: `block_created`, `block_owner_changed {"reason":"create"}`,
`block_event process_changed`, `window_created {"window_id","label"}`, then (when `focus` is true)
`active_window_changed`, then `session_view_changed`. Response: `{"window_id","block_ids","revision"}`.

### TREE-M-SPLIT-001: session.new_split
Verification: diff
Splits `anchor_id` (a block or a split) with `direction`, `side` and `ratio` (default 0.5; `0` also
means the default, and any other value outside (0, 1) is `input: validating: split ratio must be
greater than 0 and less than 1`). The new
blocks go on `side`, and the anchor keeps the other part, so `ratio` always applies to the before part.
A split that takes focus ends its window's zoom; one made with `focus: false` keeps it.
Response: `{"anchor_id","block_ids","split_ids","revision"}`.

### TREE-M-IDEM-001: Idempotency keys
Verification: diff
`session.create`, `session.new_window`, `session.new_split`, `session.new_layer` and `session.new_block` take an
optional `idempotency_key`. The first call that succeeds with a key is remembered per principal and method.
While the reply is retained, a repeat by the same principal to the same method with that key creates nothing
and gets that first reply again, whatever its other arguments or session, also from another connection. A call that fails is not
remembered, so a retry runs. A call that arrives while the first one with its key is still running waits for
it and gets its reply. The 1024 most recent successful creations with keys share their capacity
across methods and sessions. Replaying a reply does not refresh its position. With sequential calls,
adding the 1025th distinct key drops the first reply and retains the second (observed on Rex 1.0.1).
A reply lasts about ten minutes from the successful creation. An immediate retry does not extend
that interval. A repeat at 599 seconds returned the saved reply and one at 601 seconds created
again (observed).

### TREE-M-RESOLVE-001: target.resolve
Verification: diff
Given `kinds`, `queries` and an optional `scope` (`{"session":Q}`), each query resolves in this order:
full ID, label (case-insensitive), 1-based position (windows only), then an ID suffix of at least 4 hex
characters. Space before or after a query, or around a scope's session or window query, is ignored; the
result still echoes the query as sent. Each result is `{"query","status":"resolved","target":{…}}`; failures use
`"status":"not_found"` or `"ambiguous"`. A block target carries `session_id, window_id, block_id, label`
and `where` (`window N`); a window target carries `ordinal`. An empty query resolves the default
(focused) target in scope.

### TREE-M-RESOLVE-002: Ordinals do not name blocks
Verification: conformance
A bare number resolves windows by position (`where: "window N"`), but never a block: `-b 2` is
`not_found` unless a block is labelled `2`. Observed on the reference and kept.

### TREE-OWNER-001: Block ownership
Verification: conformance
A block created by an attached client is owned by that client: the server emits
`block_owner_changed {block_id, owner, reason: "create"}` after `block_created`. Blocks created by a
client that is not attached have no owner; since only an attached client may change a session
(TREE-ATTACH-001), these are the blocks of `session.create`, whose caller is not attached by it.

### TREE-OWNER-002: Release on disconnect
Verification: conformance
When an owning client disconnects, each block it owned is released with
`block_owner_changed {block_id, previous, reason: "disconnect"}`; then the revision goes up once
(`session_view_changed`), and only then is `client_disconnected` emitted. A connection that drops without
closing releases its blocks at once with `reason: "lost"` instead, and leaves later (SRV-CLIENT-004).

### TREE-M-BLOCKS-001: session.list_blocks / session.describe_block
Verification: diff
`list_blocks` returns `{"blocks":[BLOCK + "placement":"placed","window_id"]}` for every block of the session,
placed or detached (TREE-DETACHED-001, with `"placement":"detached"` and no `window_id`), in the order the
blocks were created, whatever window holds them (observed). Splitting, moving and swapping blocks, and
reordering windows, leave that order alone; the blocks of a window that `session.transfer_window` brings in
take their places among the destination's blocks by when they were created. Blocks created at the same
instant keep the order of their IDs. `describe_block` returns `{"block":…, "api":{events,methods}}`. In
nemo's `api` each method carries nemo's own `description` (constitution §4) and any `actions` it offers.

### TREE-M-BLOCKS-002: Block methods and their actions
Verification: unit, conformance
Source: rex-observed. In the `api` of `describe_block` (and of `block_creator.list`), `methods` maps each
method's short name to an object with, in this order, `description` (nemo's own words), `input_schema`
(the method's arguments, the reference's `args_schema` in `help.all`), `output_schema` and, only for a
method that offers actions, `actions`. There is no `name` or `invoke` in these entries. An action is
`{"name","title","description","category","keywords"}`; the terminal block offers two, both in category
`Pane`: `clear` (on the `clear` method, titled `Clear Terminal`) and `reset` (on `reset`, titled
`Reset Terminal`). Names, titles and categories are the reference's (`spec/api/blocks/` keeps names and
categories, nemo's code the titles); descriptions and keywords are nemo's own. The schemas are those of
`spec/api/blocks/`, without the reference's prose.

### TREE-OWNER-003: The owner in block objects
Verification: unit
A block that has an owner (TREE-OWNER-001) carries `owner`, the owning client's ID, as the last field of its
object in `session.list_blocks`, in `session.describe_block` and in the `blocks` of a view's layers. A block
without an owner has no `owner` field.

### TREE-OWNER-004: Who may own blocks
Verification: conformance
Source: rex-observed (Rex 1.0.1). `session.own_block` and `session.disown_block` take `session_id` (else
`bad_request`, "session_id is required") and `block_ids`; a missing or empty list means every block of the
session, detached ones included, in session order. Only a caller that joined this very session with
`session.attach` (or `session.bootstrap`) may call them: a connection attached to nothing gets the usual
`conflict` (TREE-ATTACH-001), and one that only follows every session with `session.attach_all` gets
`bad_request` with the message `the caller must be a client attached to the session`. A block that is not
in the session is `bad_request`, `block ID is not in the session`, and nothing changes.
Both reply `{blocks: [{block_id, owner}]}`, one entry per block named, `owner` being the owner after the call
and left out when there is none.

### TREE-OWNER-005: session.own_block
Verification: conformance
Source: rex-observed (Rex 1.0.1). Each block has at most one owner and a line of clients waiting for it.
`mode` is `take` (the default) or `request`; anything else is `bad_request`, `unknown mode "M": expected
"take" or "request"`. `take` makes the caller the owner at once; the owner it displaces goes to the head of
the line. `request` makes the caller the owner only when the block has none; otherwise the caller joins the
head of the line, unless it already waits. A client that already owns a block is left as it is. Each change
emits `block_owner_changed {block_id, owner, previous, reason}`, `previous` only when there was an owner and
`reason` being the mode; then one `session_view_changed` when a placed block changed hands.

### TREE-OWNER-006: Giving blocks up
Verification: conformance
Source: rex-observed (Rex 1.0.1). When an owner gives a block up, the block passes to the client at the head
of its line, which leaves the line, or is left without an owner when nobody waits: the line is served last
in, first out. An owner gives a block up with `session.disown_block` (`reason: "disown"`), by leaving the
session (`session.detach`, or closing its connection: `"disconnect"`) or by losing its connection (`"lost"`,
SRV-CLIENT-004). `block_owner_changed` carries the new `owner` when there is one, then `previous` and
`reason`; one `session_view_changed` follows when a placed block changed hands. `session.disown_block` on a
block the caller does not own takes the caller out of its line, silently. A client that leaves the session
leaves every line it waits in; one that loses its connection keeps its place (TREE-OWNER-007).

### TREE-OWNER-007: Restoring a lost owner
Verification: unit
Source: rex-observed (Rex 1.0.1). A block a lost client owned and that passed down its line to another
client (TREE-OWNER-006) is still given back when the lost client is taken back (SRV-CLIENT-005), as long as
no client took it with `session.own_block` meanwhile: `block_owner_changed {block_id, owner, previous,
reason: "restore"}`, and the client that held it waits at the head of the line again. When a client did take
it meanwhile, the returning owner instead waits at the head of the line (observed). A lost client that waits in a
line keeps its place in it while lost (observed); one that leaves for good leaves it.

### TREE-M-FOCUS-001: session.focus_window / session.zoom_block
Verification: diff
`focus_window` sets the active window: events `active_window_changed`, `session_view_changed`; response
`{"revision"}`. `zoom_block` toggles zoom on a block, or sets it from the optional `zoom` boolean (nemo also takes
`zoomed`), and activates its window: response `{"block_id","zoomed","revision"}`. The CLI's `zoom [BLOCK]`
takes `--on`/`--off`.

### TREE-M-LABEL-001: set_label, set_window_label, set_block_label
Verification: diff
Each renames its object; the change bumps the revision. A session rename first emits
`session_label_changed {label}` and a window rename `window_label_changed {window_id, label}`; a block rename
emits only the view change (observed).

### TREE-M-CLOSE-001: block.close, session.close_window, session.destroy
Verification: diff
Closing a block removes it from the layout (its sibling takes the parent's place) and ends its process.
When it was focused, its window focuses the most recently focused block left, showing its layer again if
it was minimized (TREE-LAYER-004).
It emits `session_view_changed` then `block_closed`, and returns `{"block_id","revision"}`. Closing the last
block of a window closes the window: `window_closed`, then `active_window_changed` when it was the active
window, before `session_view_changed`. When the active window goes away, the session consults
the server's 64 most recent distinct block visits, shared across sessions. A visit records the session
and window where it took place. Initial window creation and attachment alone leave this return
order empty for the session. Reading the initial view records a visit. Following a focused block
through a swap updates its visit. A background swap leaves it alone. Use the newest visit made
in this session whose window is still here.
With none, use the vacated position or the last window when the position is past the end (observed).
Closing the last window does not destroy the session
(TREE-EMPTY-001). `session.close_window` returns `{"revision"}`. `session.destroy` closes every block (in reverse creation order),
emits `session_destroyed` as a server-level event, and returns `{}`.

### TREE-CLI-INSPECT-001: session inspect
Verification: diff
`session inspect` prints `session:`, `label:`, `active-window:` and `windows:` lines, then `clients:` with one
indented line per attached client (`DISPLAY over TRANSPORT  AGE ago  CLIENT_ID`), a blank line, and a table
`WINDOW LABEL ACTIVE FOCUSED BLOCK BLOCKS` with full IDs, columns two spaces apart. With `--json` it prints the
`session.view` result with the `session.list_clients` list added as `clients`. Ages above a minute are nemo's own
whole-unit form (`5m`, `3h`, `2d`); only `Ns` has been observed.

## Listing and inspecting from the CLI

### TREE-M-RESOLVE-006: Pane context
Verification: unit
`target.resolve` takes an optional `context {block_id, session_id, client_id}` naming where the caller
runs. A `block_id` that does not start with `block:`, or a `session_id` that does not start with
`session:`, is `bad_request`, reported as a decoding error before anything else is checked:
`netapi: decoding args for "target.resolve": block ID must start with "block:": "ID"` (or `session ID must
start with "session:"`). The context session is the session holding the context block when that
block exists, else the context session when it exists; IDs that name nothing are ignored. Without
`scope.session`, the context session scopes block and window queries as `scope.session` would (so a block
of another session is `not_found`, even by its full ID), and `where` does not name the session; session
queries still match every session. An empty query then names: for `session`, the context session; for
`window`, the context block's window, else the session's active window; for `block`, the context block
(also a detached one), else the active window's focused block. With a `scope.session` or
`scope.window` that the context block is outside of, the context block is not used, and the scope decides
as before. nemo ignores `client_id`.

### TREE-M-COMPLETE-001: target.complete
Verification: conformance
Source: rex-observed. `target.complete` takes `kinds`, `prefix`, and the `scope` and `context` of
`target.resolve`, which it checks the same way (TREE-M-RESOLVE-006, TREE-M-RESOLVE-007). It answers
`{"completions":[{"value","form","target"}]}`, where `target` is what `target.resolve` would give for that
item (`where` included). Each item offers up to three values, each its own completion: its label (`form`
`label`, when the label is not empty), its position (`ordinal`, windows only), and the last six hex digits
of its ID (`id`). A value is offered when it starts with `prefix`, letter case and the space around
`prefix` ignored; an absent `prefix` offers everything, and full IDs are never offered.

Each kind's completions follow the previous kind's, as `kinds` lists them. Within a kind, labels come first, ordered
without regard to case, labels that differ only in case in byte order (`EDIT`, `Edit`, `edit`; observed);
then positions, in numeric order; then short IDs, in text order. Equal values keep
the order of the tree (sessions in order, then windows, then panes), except that equal pane labels are
ordered by when the panes were made, wherever a swap or a detach has put them since.

Sessions are completed from every session; clients from every client. Windows and panes come from the part
of the tree the scope or context selects, as in `target.resolve`, detached panes included unless a window
scope is given. A session or window scope that does not name exactly one session or window gives an
empty list, not an error. Fields other than these are ignored.

### CLI-CTX-001: The pane context on every command
Verification: unit, conformance
Source: rex-observed. The CLI never uses `NEMO_BLOCK`/`REX_BLOCK` or `NEMO_SESSION`/`REX_SESSION` as a
query. Instead, every `target.resolve` request that a command sends to find its session, window, block or
client carries the pane the command runs in as `context` (TREE-M-RESOLVE-006), next to the command's own
query and scope (`-s` goes as `scope.session` unchanged). The context is sent only when
`NEMO_SERVER`/`REX_SERVER` names the server the command talks to (the same socket, with or without
`unix://`). `block_id` is taken from `NEMO_BLOCK`/`REX_BLOCK` and `session_id` from
`NEMO_SESSION`/`REX_SESSION`, each only when it is the lower-case prefix (`block:` or `session:`)
followed by a UUID in any of the usual spellings (with or without hyphens, upper or lower case, in braces
or after `urn:uuid:`), and it is sent in the canonical lower-case hyphenated form. Anything else (a label,
a short or mangled ID, surrounding spaces) is left out, and with neither ID there is no `context`. So a
command left without a target acts where the server's defaults point: the pane's block, its window or its
session when the server finds them live, else the focused block, the active window or the only session.
This holds for `inspect`, `rename`, `capture`, `send`, `send-key`, `split`, `run`, `window new`, `zoom`,
`focus`, `close`, `kill`, `wait`, `do`, `api call -s`, `window ls`, `block ls` and the rest alike. `do`
resolves `-b` (as a block, in `-s`), else `-s` (as a session), else, with a pane context, the default
block when it holds a `block_id` and the default session otherwise; without any of them a script runs
with no session. A block action always resolves its block that way. The session found is attached to.

### CLI-CTX-002: whoami names the pane
Verification: conformance
Source: rex-observed. `whoami` ends with `session:`, `window:` and `block:` lines. When the pane context of
CLI-CTX-001 holds a `block_id`, the CLI resolves that ID alone (kind `block`, no `context`) and prints its
session, window and block; when it does not resolve, all three are `-`. With only a `session_id`, it
resolves that ID as a session and prints it, with `window:` and `block:` `-`. Without a pane context
all three lines are `-`.

### CLI-LS-001: Listing sessions
Verification: conformance
`ls` and `session ls` print `LABEL ID`, one row per session in `session.list` order. Like every listing
below they take `-q`/`--quiet`, which prints only the full IDs, one per line, and `--short` (default true),
whose `--short=false` prints full IDs in the table's ID columns. `--json` prints the `session.list` reply.
`--json` and `-q` together are a usage error (exit 2) in `ls`, `session ls`, `window ls`, `block ls` and
`client ls`.

### CLI-LS-002: Listing windows and blocks
Verification: conformance
`window ls` prints `# LABEL ID BLOCKS ACTIVE`: the window's position, its label, its ID, how many blocks
it holds, and `*` for the session's active window. `block ls` prints `WINDOW ID FLAVOR LABEL PLACEMENT
OWNER`, one row per block in `session.list_blocks` order: WINDOW is the position of the block's window, or
`-` for a detached block, and OWNER is the owning client's ID (short unless `--short=false`), or `-`.
`block ls -w WINDOW` lists only the blocks of that window, resolved in the session being listed, or in
every session when all are listed (CLI-LS-003); a window that does not resolve exits 3. With `--json`,
`window ls` prints the session's view and `block ls` the `session.list_blocks` reply (keeping only the
window's blocks with `-w`).

### CLI-LS-003: Listing every session
Verification: conformance
Unless `-A`/`--all` is given, `window ls` and `block ls` resolve the session to list with `target.resolve`
(the `-s` query, or the default query with the pane context of CLI-LS-004) and attach to it. When the
default query is `ambiguous` (several sessions and no context naming one) they list every session; when it
is `not_found` they fail with the target error (exit 3). `-A` lists every session whatever `-s` and the
pane context say, and `-s` then only scopes `-w`. To list every session the CLI calls
`session.attach_all {"event_scope":"session"}`, then `session.view` (and for `block ls`,
`session.list_blocks`) for each session in `session.list` order, and the rows of each session follow in
the order above. Such a table starts with a `SESSION` column holding the session's label, but only when
the server has more than one session. `-q` then prints the IDs of every row. `--json` cannot describe
several sessions, so with `-A`, or when every session would be listed, it is a usage error (exit 2) asking
for `-s`.

### CLI-LS-004: Pane context
Verification: conformance
`window ls` and `block ls` send the pane context of CLI-CTX-001 with their `target.resolve` requests. So
without `-s` they list the pane's session when the server finds it live, and `-w` looks for the window in
that session. Variables from another server, labels and stale IDs never pick a session, and the command
goes on as CLI-LS-003 says.

### CLI-BLOCK-INSPECT-001: block inspect
Verification: conformance
`block inspect [BLOCK] [-s SESSION] [-w WINDOW]` (default block as for `block rename`) prints `block:`,
`session:`, `label:`, `creator:`, `flavor:`, `host:`, `placement:`, `owner:` (`…` and the owner's short ID,
or `-`), `window:` (the full ID, or `-` for a detached block), `methods:` and `events:` (counts) lines, a
blank line, a table `METHOD DESCRIPTION` with one row per method of `describe_block`'s `api`, sorted by
name, each followed by a row `  action NAME` and the action's title for every action the method offers, a
blank line, and `EVENT` followed by the event names, sorted, one per line. `--json` prints
`{"session_id","block","api"}` with the server's `block` and `api`.

### CLI-OUT-001: Text output is safe to print
Source: nemo-choice
Verification: unit
Text-mode output (tables, `events` lines, `session inspect`) escapes C0 and C1 control characters and DEL in
server-supplied strings as `\xNN`, so labels set by any same-user client cannot drive the terminal that
prints them. `--json` output is escaped by JSON itself.

### CLI-OUT-002: Usage errors show the usage line
Verification: conformance
Source: rex-observed. Every error that ends with exit code 2 (unknown flag or command, wrong number of
arguments, conflicting flags, an invalid value) is followed on stderr by a blank line, `Usage:`, the
command's usage line indented by two spaces, a blank line, and `Run "nemo COMMAND --help" for more
information.` Arguments that need no server (flag groups, JSON arguments, missing input to `send`) are
checked before connecting, so these errors come out even when no server runs.

### TREE-M-RESOLVE-003: Window scope
Verification: conformance
`target.resolve` also takes `scope.window`, a window query resolved within the scoped session (or within
every session when there is no session scope). Block and window queries then match only inside that
window, and an empty block query names the window's focused block. A window scope that matches no
window, or more than one, makes every query in the request `not_found` or `ambiguous`, with a `reason`
naming the window scope. A window scope on a request for `window` or `session` targets fails with
`bad_request`.

### TREE-M-RESOLVE-007: Refused combinations and the not-found reason
Verification: unit, conformance
Source: rex-observed. `target.resolve` refuses with `bad_request` a request with no kinds (`target requests
require at least one kind`). Then it looks at each kind in the order given, and refuses the first one that
is a client after another kind, or another kind after a client (`client targets cannot be resolved
together with sessions, windows, or blocks`); that is unknown (`target requests support sessions,
windows, blocks, and clients only`); or that repeats an earlier one (`kinds[N] duplicates "KIND"`, N
counted from 0). Only then, again in the order given, it refuses `session` with any `scope` object, even an empty one (`session target requests do not
accept a scope`), and `window` with a window scope (`window target requests do not accept a window
scope`). A query of a request that names several kinds and matches nothing is `not_found` with the reason
`no A or B matched`, or `no A, B, or C matched` for three, the kinds in the order given; a request for one
kind gives no reason. Scope failures and the default-target reasons keep their own reasons.

### TREE-M-RESOLVE-005: Ambiguity and where
Verification: unit
An `ambiguous` result carries `candidates`, the targets the query matched at the stage that decided it,
all of the first kind `kinds` names, then all of the next, and so on, panes by creation time,
wherever a swap or a detach has put them since (observed)
(for the default query, every session; for an ambiguous session or window scope, the sessions or windows
that scope matched). Without a session scope on a server with more than one session, `where` names the
session: `window N of LABEL` for a block, `in LABEL` for a window (which otherwise has no `where`). A
failed result explains itself in `reason`: the default query on a server without sessions (nemo: `there
are no sessions`), the default query with several sessions and no scope (nemo: `more than one session
exists`, adding `; choose one with -s` when blocks or windows are asked for), the default block or window
of a session without windows (`session has no windows`), and a session scope that fails (`session scope:
session "Q" not found` or `is ambiguous`). Client results carry candidates too.

### CLI-TARGET-ERR-001: Target errors
Verification: conformance
A target that does not resolve exits 3 with `KIND target NAME not found` or `KIND target NAME is ambiguous`,
where NAME is the quoted query or `default`, followed by `: REASON` when the server gave one. An ambiguous
target then lists its candidates, one per line, indented by two spaces, in aligned columns two spaces
apart: the kind (only when the candidates are of more than one kind), the label, `…` and the last six
characters of the ID, and `where`. Trailing blanks are dropped.

### TREE-M-RESOLVE-004: Client targets
Verification: conformance
With `kinds` `["client"]`, queries resolve control connections: full ID, label (case-insensitive), then an
ID suffix of at least 4 hex digits. A target is `{"kind":"client","client_id","label","where":"NAME
VERSION"}`. An empty query resolves the only connected client of kind `app`; with none it is `not_found` with a
`reason`.

### CLI-KILL-001: Killing several sessions
Verification: conformance
`kill SESSION...` and `session kill SESSION...` need at least one argument. Every SESSION is resolved
before any session is destroyed, so one unknown name (exit 3) leaves every session running. A session
named twice is destroyed once.

### CLI-CLOSE-001: Closing several windows or blocks
Verification: conformance
`window close WINDOW...` and `block close BLOCK...` need at least one argument and resolve every target
first, so a position such as `2` keeps naming the window it named before anything closed, and an unknown
target closes nothing. Targets are then closed in order; naming one twice fails on the second with the
server's `not_found` (exit 3), as observed.

### CLI-RENAME-001: Optional rename targets
Verification: conformance
`session rename [SESSION] LABEL`, `window rename [WINDOW] LABEL` and `block rename [BLOCK] LABEL` take one or
two arguments; with one, it is the label and the target is the server's default for an empty query with
the pane context of CLI-CTX-001: for a session, the pane's session, else the only session; for a window,
the pane's window, else the active window of the default session; for a block, the pane's block, else the block focused in the default session's active window.

### CLI-WINDOW-INSPECT-001: window inspect
Verification: conformance
`window inspect [WINDOW]` (default as for `window rename`) prints `window:`, `session:`, `label:`,
`active:` (`true`/`false`), `focused-block:`, `zoomed-block:` (`-` when none) and `blocks:` (a count)
lines, a blank line, and a table `BLOCK LABEL FLAVOR FOCUSED` with full IDs, one row per block of the
window in layer order. `--json` prints the window object of `session.view` with `session_id` first.

### CLI-SESSION-NEW-001: session new
Verification: conformance
`session new` is the same command as `new`. Both take `--window LABEL`, which labels the first window.

### CLI-BLOCK-TYPES-001: block types
Verification: conformance
`block types` prints a table `FLAVOR TITLE DESCRIPTION`, one row per flavor of `block_creator.list`,
sorted by flavor. `--json` prints the reply as it is.

### CLI-USAGE-001: Usage lines
Verification: conformance
A command that groups subcommands shows `nemo GROUP [command] [flags]` as its usage line, in `--help` and
after a usage error; an unknown subcommand is a usage error (exit 2) naming the group. `do` reads
`(ACTION | SCRIPT | -e CODE) [KEY=VALUE...]`, `window new` reads `[-s SESSION] [LABEL] [-- COMMAND...]`,
and `block call`/`api call` name their argument `ARGS`. Every `ls` command may also be spelt `list`, and
`api list` may be spelt `api ls`.

### CLI-HELP-001: Help layout
Verification: conformance
`--help` prints the description, a blank line, then `Usage:`, `Commands:` (each name with its aliases, as
`ls, list`), `Options:` (the command's own flags) and `Global options:` (the flags every command takes, in
the order `-S`, `-C`, `--autostart`, `--timeout`, `--color`, `-v`), each section after a blank line and with
no closing hint line. Flags appear in definition order, `-h` last, a flag's value is named in
capitals (`--session SESSION`), and a default is shown unquoted. The top-level help sorts its commands into
the reference's groups (`Common commands:`, `Layout:`, `Resources:`, `Automation:`, `Server:`, `Other:`)
and its options by name. The `window` and `block` groups take no `-s` of their own: each subcommand that
acts in a session has its own `-s`, and `block new`, `block types` and `block stream` refuse it as an
unknown flag (exit 2). Descriptions are nemo's own.

### CLI-COLOR-001: Color and verbosity
Verification: conformance
`--color WHEN` takes `auto` (the default), `always` or `never`; anything else is a usage error (exit 2)
naming the three. Color applies to the `Error:` prefix of an error, printed bold red: with `always`
always, with `never` never, and with `auto` when stderr is a terminal and `NO_COLOR` is unset or empty.
`-v`/`--verbose` may be repeated and is accepted everywhere; like the reference's, it prints nothing more
today.

### CLI-SHELL-001: Shell flags
Verification: conformance
`new`, `session new`, `window new`, `run` and `split` take `--shell SHELL` and `--interactive`, sent as the
terminal options `shell` and `interactive` (TERM-SHELL-001); `--shell none` also sends `login: false`.
Both are checked before connecting, as usage errors (exit 2): `--shell` without a command, and
`--interactive` without a command or with `--shell none`. `run` and `split` also take `-w WINDOW`, which
picks the focused pane of that window to split, resolved with the session and window scopes together. On
`run`, `--split DIRECTION` makes it split a pane instead of opening a window, placed by `--ratio`, `-b` and
`-w`; any of those three without `--split` is a usage error. `run` and `split` take `--label`; only they and `window new`
take `--focus`.

### CLI-FOCUS-001: Request fields as the reference sends them
Verification: unit
Source: rex-observed (requests compared through `tools/sockproxy`). `split` and `run --split` send `focus`
in `session.new_split` only when it is true (the server's default is off); `window new` sends it in
`session.new_window` only when it is false (the default is on), while `run` without `--split` always sends
it. `block call` without ARGS sends `block.method` with no `args`; `block types` sends `block_creator.list`
with no payload, and `config reload` sends `server.config_reload` with `{}`.

## Sessions without windows

### TREE-EMPTY-001: A session outlives its windows
Verification: conformance
A session stays when its last window closes, whether through `session.close_window`, `block.close`, its
last program exiting, or `session.transfer_window` moving the window away; only `session.destroy` removes a
session. `session.create` without `initial_windows` makes such a session and its reply then has no
`initial_windows`. For a session without windows:
- `ls` lists it, `session.view` (and the view of `session.attach`) has no `active_window_id` and no
  `windows`, and `session.list_blocks` lists only its detached blocks;
- `target.resolve` of the default block or window in it is `not_found` with the reason `session has no
  windows`, so `split`, `send`, `capture`, `zoom` and `block focus` fail with exit 3 when they default to
  it, and `session inspect` prints no window table;
- `session.focus_next_window`, `session.focus_previous_window`, `session.focus_next_pane`,
  `session.focus_previous_pane`, `session.focus_direction`, `session.zoom_block` and
  `session.close_window` fail with `conflict` (409), message `session has no windows`;
- `session.new_window` (so `window new` and `run` without `--split`) works and makes the new window the
  active one.
The events of the last window closing are those of TREE-M-CLOSE-001 with an empty
`active_window_changed {}`; no `session_destroyed` follows. With `--exit-empty`, a session without windows
still counts as a session (SRV-LIFE-002).

## Detached blocks

### TREE-DETACHED-001: session.new_block
Verification: unit
`session.new_block {session_id, flavor, label?, options?}` creates a block that belongs to the session but
to no window (a detached block). Rex 1.0.1 offers no CLI command for it (`block new` is not implemented,
CLI-STUB-001), only this method. `flavor` is required (`bad_request` without it); a flavor nemo cannot
create is `not_found` with `block flavor not found: "FLAVOR"`. Options are those of the flavor: a terminal
block's (TERM-SPAWN-001, TERM-SHELL-001), an fs block's (FS-BLOCK-001), a tunnel's (FWD-BLOCK-002) or an
onboarding block's (ONBOARD-BLOCK-001); TREE-FLAVOR-001 says how blocks that are not terminals differ. The session may have no windows. Events: `block_created`,
`block_owner_changed {reason: "create"}` when the caller is attached, then `block_event process_changed`;
the view does not change, and the reply is `{"block_id","revision"}` with the session's current revision.
`target.resolve` finds detached blocks by ID, label and ID suffix; the target has no `window_id`, and
`where` is `detached`, or `detached in LABEL` when it names the session (TREE-M-RESOLVE-005). A default
(empty) block query never names a detached block. `session.describe_block` reports
`"placement":"detached"`, and `block ls` prints `-` in its WINDOW column.

### TREE-DETACHED-002: Living outside a window
Verification: unit
A detached block takes block methods (`write`, `capture`, …), data streams and `block.close` like any
block. Closing it, its program exiting (with `exit.on_completion`), renaming it, and releasing it when its
owner disconnects emit their usual block events but change no view: the revision stays and no
`session_view_changed` is sent. `session.focus_block`, `session.zoom_block`, `session.swap_blocks`,
`session.resize_pane`, a `session.new_split` anchor and a `session.move_block` anchor fail with
`not_found` (`block ID not found in any window`). `session.move_block` with a detached `block_id` places it
beside the anchor as a move would, takes it out of the detached list, and bumps the revision once.
`session.destroy` ends detached blocks with the others.

### TREE-DETACHED-003: Ephemeral blocks
Verification: unit
Source: nemo-choice. `session.new_block` also takes the terminal option `ephemeral` (boolean, default
false), which the reference does not have. `true` marks the new block as one that serves a single task,
as the terminal of `rex.exec.session` does (LUA-EXEC-005): the block behaves like any detached block,
but while it is detached it is never written to a snapshot (PERSIST-RESTORE-005). The mark is kept on the
block by the server and only the creating request can set it; neither the label nor a rename sets or
clears it, and nothing reports it. Layout requests (`session.create`, `session.new_window`,
`session.new_split`) ignore the option, and `block_creator.list` leaves it out of `options_schema`, which
keeps listing only the options shared with the reference.

### TREE-FLAVOR-001: Every flavor, detached or placed
Verification: conformance
Every flavor the reference has can be made by `session.new_block` and placed by a layout
(`session.create`, `session.new_window`, `session.new_split`, and nemo's `nemo.window.apply_layout`): the
terminal, fs (020), the two tunnels (020) and onboarding (022). Both ways make the same block, with the same default
label and the same checks of its options, and give it to the creating client. Blocks that are not
terminals have no program and no screen: they take their own block methods, and a terminal's methods
called on one are `method_not_found`; in a window they are split, focused, zoomed, moved, swapped and
closed like any pane. `session.describe_block` gives each block the `api` of its own creator. A terminal
block asked for a method the terminal does not have answers `method_not_found` `method not found: "M"`,
as any block does.

## Attachment

### TREE-ATTACH-001: Session methods need an attached caller
Verification: unit, conformance
Source: rex-observed. A control connection may read or change a session only while it is attached to it
(TREE-ATTACH-003). Otherwise a request that names the session in `session_id` fails with `conflict` (409),
message `stream is not attached to session SESSION_ID`. The router checks this for every request whose
`session_id` names a session, before it looks the method up (TREE-ID-002), so even `server.version` or an
unknown method is refused for a session the caller is not attached to. The methods that read their
`session_id` themselves check it later in their own order. Among them are `client.key` (KEY-FN-004) and
`client.action` (TREE-ATTACH-004). This covers each method scoped to a single
session: `session.view`, `session.list_clients`, `session.list_blocks`, `session.describe_block`,
`session.help`, `session.new_window`, `session.new_split`, `session.new_block`, `session.new_layer`,
`session.focus_window`, `session.focus_block`, `session.focus_direction`, `session.focus_next_pane`,
`session.focus_previous_pane`, `session.focus_next_window`, `session.focus_previous_window`,
`session.zoom_block`, `session.set_label`, `session.set_window_label`, `session.set_block_label`,
`session.set_layer_state`, `session.close_window`, `session.close_layer`, `session.raise_layer`,
`session.lower_layer`, `session.resize_layer`, `session.float_block`, `session.detach_block`,
`session.own_block`, `session.disown_block`, `session.move_block`, `session.swap_blocks`,
`session.resize_pane`, `session.move_window`, `session.transfer_window` (for its source `session_id`; the
destination needs no attachment), `session.move` (for `session_id`; `before_session_id` needs none),
`session.destroy`, `block.close`, `block.method`, `block.event`, `data.connect`, `client.key`,
`focus_history.reverse` when it names a `session_id`, and the block methods called by their full name
(LUA-CALL-003), whose `CREATOR.METHOD` is checked first. Methods nemo does not implement yet are refused
the same way before they report `not_supported`. The rest need no attachment unless they name a session
in `session_id`. These are `session.create`, `session.list`, `target.resolve`, `target.complete`,
`server.*`, `help.all`, `hosts.*`, `block_creator.list` and `client.inspect`. `session.attach`,
`session.detach`, `session.attach_all`, `session.bootstrap` and the other `client.*` methods never need
one.

### TREE-ATTACH-002: Order of the checks
Verification: unit, conformance
Source: rex-observed. The attachment is checked once the request's `session_id` has been read and found,
and before anything else in the payload is looked at. So a payload whose `session_id` cannot be read is
`bad_request`, and a `session_id` that names no session is `session_not_found` (404, `session ID not
found`), even when the caller is not attached; but for a session that exists and a caller that is not
attached, the `conflict` wins over every other mistake in the payload (a missing or unknown block or
window, a bad direction, ratio or label, a missing layout or flavor). A request without a `session_id`
is left to the method. A malformed `session_id`, such as `foo` or `session:zzz`, is not a session at all.
The router passes over it, and the method refuses it with `bad_request` (TREE-ID-002).

### TREE-M-REQUIRED-001: Missing fields
Verification: unit, conformance
Source: rex-observed. After the session checks (TREE-ID-002, TREE-ATTACH-002), a `session.*` method
refuses a request that leaves out fields its input schema requires (`spec/api/methods/`), except
`session.attach_all`, `session.bootstrap` and `session.transfer_window`, which word their own checks. The
answer is `validating input: validating root: required: missing properties: ["a" "b"]`, naming every
absent field in the schema's order. A field sent as `null` is present for this check; methods that are
not implemented yet check too. The reference checks the type and format of the fields that are sent
before this; nemo checks them after (DEV-061).

The fields the schemas leave optional, or that are sent as `null`, are then read as follows:
- `session.zoom_block` without a block zooms (or unzooms) the active window's focused pane;
  `session.close_window` without a window closes the active window;
- `session.focus_block` and `session.set_block_label` without `block_id` or `window_id` answer `input:
  validating: block_id is required`; `session.focus_window` and `session.set_window_label` without
  `window_id`, `input: validating: window_id is required`;
- `session.new_window` and `session.new_split` without a layout answer `input: validating: layout is
  required`;
- `session.describe_block` names the block it did not find as `block not found: ID`, the zero block ID
  when none was sent;
- `block.event` without `event` answers `event is required`, and with an event that has no `type`,
  `netapi: decoding args for "block.event": event type is required`, before the block is looked up;
- `data.connect` with an empty `data_ref_id` answers `invalid data reference: reference is empty`. Then
  the block is looked up (without one, `block not found:` and the zero block ID), and only then is the
  reference's format checked.

### TREE-UNDO-001: Holding a closed pane or window
Verification: unit, conformance
Source: rex-observed. `block.close` and `session.close_window` take `undoable` (a boolean). When it is true
and the session has the caller attached, what they close is held instead of ended: its programs keep
running, it leaves the view and every list (`describe_block` answers `block not found: ID`), and only
`session_view_changed` is sent, with no `block_closed`. A pane that was the last of its window takes the
window along, with `window_closed` and `active_window_changed`. The answers are those of an ordinary close.
A hold lasts 60 seconds, as measured on Rex 1.0.1 (an undo at 55 seconds works, at 65 it does not). A
detached block, or a caller that is not attached, closes at once.

### TREE-UNDO-002: Holding a destroyed session
Verification: conformance
Source: rex-observed. `session.destroy` with `undoable` true, from a client attached to a session that has
at least one window, destroys the session for everyone (owners give their panes up with reason
`disconnect`, then `session_destroyed`; no `block_closed`) but keeps it and its programs, hidden, for the
same 60 seconds.

### TREE-UNDO-003: When holds end
Verification: unit, conformance
Source: rex-observed. A hold ends when its time is up, when its client leaves the session (`session.detach`)
or the server (a closed connection, or a lost client that does not come back), when the session is
destroyed for good, and when the server stops. Its programs then end; for a held pane or window, each of
its panes gets `block_closed` at that moment. A hidden session ends without events. When a client destroys
a session undoably, its own holds in that session last; other clients' end, as they left it.

### TREE-UNDO-004: client.undo_close
Verification: unit, conformance
Source: rex-observed. `client.undo_close` brings back the calling client's newest hold that has not ended,
in whichever session; each client keeps one history for the whole server, newest first, with no redo.
`client_id` is refused, whatever its value (`client undo close request: decoding client.undo_close input:
"client_id" is not accepted: the request always acts as the calling client`); with nothing held, it answers
`not_found`, `nothing to undo`. The answer is `{session_id, window_id, block_id}`: the restored pane, or the
focused pane of the restored window (or of a restored session's active window).
- A pane goes back into its old split (with the split's ID, direction and ratio), around the sibling that
  took the split's place. When that sibling is gone, the pane comes back in a new window at the end.
- A window comes back with its ID, at its old place in the window order, with its layout.
- The restored window becomes active (`active_window_changed`). A restored pane is focused; a floating zoom
  ends, and the tiled zoom too when the pane comes back into the tiled layer; a restored window keeps the focus and both zooms it had (observed). Then
  `session_view_changed`, `block_owner_changed` with reason `take` for each restored pane (now owned by the
  caller; no `previous` when the caller owned it already), and `session_view_changed` again.
- A session comes back with its ID at its old place in the session list (`session_created`, then
  `session_moved` unless it is last), with no client attached and no pane owned.
- Bringing something back does not check the window and pane limits (TREE-CAP-002, TREE-CAP-003): what was
  held counted against them before it was closed.

### TREE-UNDO-005: Programs that end while held
Verification: conformance
Source: rex-observed. A held pane whose program ends, and that closes when its program does, sends nothing
at that time. `client.undo_close` drops such panes first: each gets `block_closed` (none in a hidden
session), a held window comes back without them, and a hidden session comes back without them and without
the windows they leave empty. A held pane, or a window with no pane left, is then not brought back; its hold
is forgotten and the next newer-to-older hold is undone instead, or the answer is `nothing to undo`.


### TREE-LAYER-001: Floating layers
Verification: conformance
Source: rex-observed. A window has a tiled layer, which stays (with its `layer_id`) when it holds no block,
and floating layers over it, kept back to front. Each floating layer has its own layout, drawn within its
`bounds` `[x, y, w, h]`. The view lists the tiled layer first (its `layout` is `null` when empty), then the
floating layers back to front, each with `kind` `floating`, `bounds`, `state` `minimized` when minimized,
and a layout whose rects lie within the bounds. `session.list_blocks` lists a floating block as placed in
its window. `session.new_layer {session_id, window_id?, bounds, layout, focus?}` opens a layer at the front
of the window (default the active one) with new blocks, owned by the caller (`block_created` for each, then
`session_view_changed`); with `focus` its first block is focused and its window made active. It answers
`{layer_id, block_ids, revision}`. Bounds are an array or `{x, y, w, h}`; anything but four numbers is
`decoding input: rectangle must be [x, y, w, h], got N numbers`, and bounds that are not finite, positive in
size and within the unit square are `input: validating: bounds must be a finite normalized rectangle with
positive size contained within the unit square`. Without windows, `new_layer` is `conflict` (`session has no
windows`).

### TREE-LAYER-002: Floating a block and closing a layer
Verification: conformance
Source: rex-observed. `session.float_block {session_id, block_id, bounds}` lifts a block out of the tiled layout
into a layer of its own, placed frontmost, and answers `{layer_id, revision}`; focus stays, and a zoom on the block ends.
A block already floating is `bad_request` (`block ID is already in floating layer LAYER`); a detached one is
`not_found` (`block ID not found in any window`). `session.close_layer {session_id, layer_id}` ends the
layer's blocks (`block_closed` for each, then `session_view_changed`) and answers `{revision}`; the tiled
layer cannot be closed (`cannot close tiled layer ID`). A window left with no block closes.

### TREE-LAYER-003: Stacking and bounds
Verification: conformance
Source: rex-observed. `session.raise_layer` and `session.lower_layer {session_id, layer_id,
relative_layer_id?}` restack a floating layer: frontmost or backmost, or directly above or below
another floating layer of the same window. `session.resize_layer {session_id, layer_id, bounds}` sets its bounds.
Each answers `{revision}`; a request that changes nothing keeps the revision and sends no event. Errors:
`input: validating: layer_id is required`; `decoding input: layer ID must start with "layer:": "X"`; `layer
ID not found`; `input: validating: relative_layer_id must identify a different layer`; `cannot raise or
lower tiled layer ID`; `relative layer ID is a tiled layer, not a floating layer`; `relative layer ID is not
in the same window as layer ID`; `cannot resize tiled layer ID`.

### TREE-LAYER-004: Minimizing and focus
Verification: conformance
Source: rex-observed. `session.set_layer_state {session_id, layer_id, state, focus?}` sets `state` `normal`
or `minimized` (else `input: validating: state must be 'normal' or 'minimized'`). `focus` needs `normal`
(`input: validating: focus needs state to be 'normal'`) and also brings the layer to the front, focuses its
remembered block (else its first, also when that block has since left the layer, as after a swap; observed)
and activates its window, all in one revision. A layer's remembered block is set by a focus request (a
focus, a zoom, a split or new layer with focus, focus that follows a block swapped across windows) and by a
swap of the focused block within the active window, even when that block already had focus; focus that a
move, a float or a swap hands to a block leaves it as it was (observed). The tiled layer cannot be minimized (`cannot change
tiled layer state ID`); `normal` on it changes nothing. A layer that holds the window's last shown panes
cannot be minimized (`cannot minimize layer ID: it has the window's last visible panes`). Focusing a block
in a minimized layer shows the layer again. For pane return, use the same 64 most recent
distinct block visits as TREE-M-CLOSE-001, considering the blocks now in this window. A swapped
block brings its place in that order. The first pane of a session is selected on creation. Reading
the initial view visits it, while attaching alone does not. Activating a window records a visit
to its selected block, including activation by a move, a zoom request or closing the active window.
A background selection change leaves this order alone. A new background window remembers its
initial tiled selection as a layer preference, without a visit to that block. Each window also
remembers which of its layers had focus most recently and, for each layer, the
block that had focus there last. Where focus goes when it has to move, all observed:
- the focused block's layer is minimized: the shown layer that had focus most recently, on the
  block that had focus there last, or on its first block when that one has left the layer; else the
  tiled zoom, else the tiled block that had focus last, else the first tiled block, else the shown block
  beside it in pane order (as below), else the first block of the front-most shown layer;
- the focused block moves to another window: see LAYOUT-MOVE-001 (pane order, not the history);
- after closing or detaching the focused block, prefer the most recently focused surviving block,
  showing its layer if needed. Otherwise take the preceding shown pane in layout order, or the next
  shown pane. A floating pane sees only the zoomed tiled pane during a tiled zoom. If every remaining
  pane is hidden, repeat the neighbour choice among those panes and show the selected layer.
- after closing the entire layer, use the same history first. Without a visit, apply the usual
  layer selection if tiled panes or a previously selected visible layer remain. A layer remembers
  its place even if its previously selected pane left. In that case select its first pane. Otherwise
  take the last pane of the preceding visible layer, or the first pane of the next visible layer.
  If every remaining layer is hidden, show the most recently selected layer, defaulting to the
  first pane in layout order when there is no previous selection.
Focus that falls back to a block of a hidden layer (showing it again), and focus handed to the block beside a
moved one, do not make that block its layer's remembered one (observed).
The history is not saved: after a restart a window starts with none, so the pane order decides. Each
layer's last focused block is saved, and which layers had focus most recently, so showing a floating layer with `focus` after a restart focuses it
again, and focus that falls back to the tiled layer goes to its last focused block (observed).
A window's focused block is never left in a minimized layer: whatever puts focus there (a zoom, a split,
a move or a swap) shows the layer again. When the last shown block of a window closes while minimized
layers remain, the most recently focused of their blocks (else the first block of the front-most one) is
focused and its layer shown, so the window still has a focused block.

### TREE-LAYER-005: Pane order
Verification: conformance
Source: rex-observed. `session.focus_next_pane` and `session.focus_previous_pane` go through the tiled
layout, then the shown floating layers from back to front; `session.focus_direction` considers the shown
floating panes with their rects too.

### TREE-LAYER-006: Zooming a floating block
Verification: conformance
Source: rex-observed. A window keeps two zooms apart: the tiled layer's and a floating block's. Zooming a
tiled block sets the first, zooming a floating block the second, so a floating zoom can sit over a tiled
one. `tiled_zoomed_block_id` is the tiled layer's zoom and `zoomed_block_id` the zoom of the focused block's
layer. The tiled zoom lasts while focus is on its block or on any floating block (focus that moves to
another tiled block ends it); a floating zoom lasts while its block has focus. So focusing a floating
block, or closing or minimizing one, keeps a tiled zoom, which shows again when focus comes back to the
tiled layer. A block that moves between the tiled layer and a floating one, by `move_block`, `swap_blocks`
or `float_block`, loses its zoom. Both zooms are kept across restarts.

### TREE-LAYER-007: Layers across restarts
Verification: unit
A window's floating layers are kept in the snapshot, with their IDs, bounds, order, state and layouts, and
come back with it.

### TREE-DETACH-001: session.detach_block
Verification: conformance
Source: rex-observed. `session.detach_block {session_id, block_id}` takes a placed block out of its window;
its program keeps running and it is listed as detached. Only `session_view_changed` is sent; a block already
detached changes nothing and keeps the revision. Its window closes when it held nothing else, and a
floating layer goes with its last block. An unknown block is `not_found` (`block not found: ID`).

### TREE-ATTACH-003: What counts as attached
Verification: unit, conformance
Source: rex-observed. Attachment belongs to one connection: another connection of the same user is not
attached because this one is. A connection is attached to a session from its `session.attach` until it
closes or detaches (TREE-BOOT-005); attaching again changes nothing. `session.bootstrap` attaches too
(TREE-BOOT-002). Creating a session does not attach its creator, so a client
that creates a session and then changes it attaches in between, as the CLI does. A connection that
called `session.attach_all` (either scope) counts as attached to every session, including sessions
created after the call, until it closes. A destroyed session is `session_not_found` for everyone.

### TREE-ATTACH-004: Actions and the configuration's Lua
Verification: unit, conformance
Source: rex-observed; nemo-choice for the last sentence. `client.action` with a `session_id` and an
undotted action name (a configuration action, defined or not) checks that session as TREE-ATTACH-002 does
before it looks the action up, so an unknown action named for a session the caller is not attached to is
`conflict`. A block action (`CREATOR.METHOD`) is first resolved as LUA-ACTION-002 says, then refused the
same way when the block method runs. The Lua of the configuration file never has a connection of its
own: an action and a key-bound function call the API in-process as the connection that invoked
them (LUA-ACTION-003, KEY-FN-001), so their calls are checked against that connection's attachments;
an action run without a `session_id` may create a session but cannot change it until it is attached
to it. A script (`nemo do`) calls through the CLI's own connection, which the CLI attaches to the
script's session before the script starts (LUA-SCRIPT-001); a script that reaches another session
attaches to it itself. Requests that the server makes for itself, without any connection, are not
checked (nemo-choice; nemo makes none today).


### TREE-BOOT-001: Bootstrap reply
Verification: conformance
Source: rex-observed. `session.bootstrap` is meant as a client's first request. It needs `event_scope`
(`all` or `session`; anything else, or none, is `bad_request` saying `event_scope must be "all" or
"session"`) and starts watching events as `session.attach_all` with that scope does (EVT-ALL-001). The
reply has, in this order: `client_id`; `server_status`, what `server.status` reports; `attach_all`,
`{"sessions": [...]}` with each session's `session_id` and `label` as `session.attach_all` returns them;
`selected_session`; `attached_sessions` when there are any; `data_tickets` when there are any.

### TREE-BOOT-002: Which sessions are attached
Verification: conformance
Source: rex-observed. With `attach_session_ids` (an array, even an empty one), the connection attaches to
each listed session in order, skipping IDs that name no session and repeats; `selected_session` is
`null`, and `attached_sessions` lists `{"session": {"session_id", "label"}, "view": VIEW}` for each, where
VIEW is what `session.view` returns. Without it, the session named by `preferred_session_id` is attached,
or, when that names none or is absent, the first session; `selected_session` is that session in the same
`{"session", "view"}` form, or `null` when the server has no session. An attached session announces the
client as `session.attach` does (TREE-ATTACH-003).

### TREE-BOOT-003: Data tickets
Verification: conformance
Source: rex-observed. `data_tickets` asks for at most 8 kinds of data connection, each
`{"creator_name", "data_ref_id", "subprotocol"?}`; more is `bad_request` (`data_tickets has N entries,
more than the limit of 8`). For every attached session, every block placed in its windows whose creator
is `creator_name` gets a ticket as `data.connect` would give it (DATA-TICKET-001), listed as
`{"session_id", "block_id", "data_ref_id", "subprotocol"?, "ticket", "expires_in_ms"}`;
`subprotocol` is left out when the request left it out. A request matching no block gives no tickets
and no `data_tickets` field. (The reference does not check `data_ref_id` here; nemo does not either.)

### TREE-BOOT-004: Bootstrap without sessions
Verification: conformance
Source: rex-observed. On a server with no session, `attach_all.sessions` is `[]` and `selected_session` is
`null`; the connection still watches events, so it learns of sessions created later.

### TREE-BOOT-005: Detaching
Verification: conformance
Source: rex-observed; nemo-choice for the ownership reason. `session.detach` with a `session_id` ends the
connection's attachment to that session and replies `{}`: the session's other clients get
`client_disconnected` for it, blocks it owned there are released (`block_owner_changed` with reason
`disconnect`, as for a closed connection), and the session's methods are refused again (TREE-ATTACH-001).
Detaching from a session it is not attached to, or that does not exist, also replies `{}` and announces
nothing. A missing `session_id` is `bad_request`. A connection that called `session.attach_all` stays
attached to every session through it.
## Limits

### TREE-CAP-001: At most 64 sessions
Verification: unit, conformance
Source: rex-observed. The limit of 64 is the default; `limits.sessions` changes it
(CFG-SET-004, nemo-choice, DEV-053), and the messages name the limit in force. `session.create` on a server that already has 64 or more sessions fails with
`conflict` (409), message `server already has its maximum of 64 sessions; destroy one before creating
another`, and creates nothing. The limit is checked only there: restoring saved sessions at start-up
(PERSIST-RESTORE-001) restores every one, even beyond 64, and later creations are refused until fewer
than 64 remain. No other method creates a session: `session.transfer_window` needs an existing
destination. `nemo new` and `nemo session new` print the error and exit 1, as every failed request does.

### TREE-CAP-002: At most 64 windows per session
Verification: unit, conformance
Source: rex-observed. The limit of 64 is the default; `limits.windows` changes it
(CFG-SET-004, nemo-choice, DEV-053), and the messages name the limit in force. A session holds at most 64 windows. `session.new_window` on a session that has 64
fails with `conflict`, message `limit reached: the session already has its maximum of 64 windows; close one
before opening another`; `session.transfer_window` into such a session fails with the same message
ending `close one before moving another in`. `session.create` with more than 64 `initial_windows` fails
with that first message prefixed by `initial_windows[64]: ` and creates nothing.

### TREE-CAP-003: At most 64 panes per window
Verification: unit, conformance
Source: rex-observed. The limit of 64 is the default; `limits.panes` changes it
(CFG-SET-004, nemo-choice, DEV-053), and the messages name the limit in force. A window holds at most 64 placed blocks. A request that would leave a window with
more fails with `conflict`, message `limit reached: window WINDOW_ID would have N panes, more than its
maximum of 64; close a pane or use another window`, and changes nothing: `session.new_split` (N counts
the blocks of its layout), `session.new_window` and `session.create` with a layout of more than 64 blocks
(the latter prefixed by `initial_windows[I]: `, the message naming an ID that no window keeps), and
`session.move_block` bringing a block from another window or from the detached blocks into a full window.
Moving a block within its window and swapping blocks do not change counts and are allowed. Detached
blocks (TREE-DETACHED-001) are not limited.
