# Rex Server 1.1.0 preview 5

The target for this increment is server commit 842ee84a, API revision 77.
The graphical app has its own version numbers. Reference commands ran under a temporary HOME
on a private Unix socket. The revision-31 control client remains a compatibility target.
These rules supersede the corresponding 1.0.1 observations in earlier feature notes.
The machine-readable contract is in `spec/api`. See also `validation.md` and `deviations.md`.

Status: implemented
Source: rex-observed
Verification: unit, conformance

### PROTO-PREVIEW-001 — Negotiation and descriptions
The server MUST advertise 77 and negotiate at most the client's requested revision. A
reconnection MUST use its new handshake. Legacy revision-31 clients MUST still work.
The current protocol includes the owning layer, the execution host, block UI types,
supported drop types, drag and open capabilities, action metadata and default key
bindings where applicable. Descriptions MUST distinguish an empty list from a missing
capability. API schemas MUST contain interface data only.

### TERM-BATCH-001 — One input operation
`input` MUST check the whole ordered list of parts before queueing any bytes. A part
selects exactly one of text, paste or key. Keys and pastes use terminal modes and the
result reports encoded bytes. The CLI's `send --submit` and `block send --submit` MUST
strip one trailing line ending, paste the rest and press Enter in one operation. Plain
send MUST remain literal. A text drop MUST paste its content. File paths supplied by
a drag or upload MUST be quoted as arguments, never executed by the server.

### TERM-AREA-001 — Bounded formatting
`format.area` MUST select inclusive endpoints from the active screen, complete screen,
history or cursor. Reverse endpoints, a rectangle and omitted ends MUST work. The rest
of the formatting options MUST retain their meaning. Invalid points MUST be rejected.

### TREE-PREVIEW-001 — Focus, placement and undo
`server.focus_history.reverse` MUST step through prior live visits, supporting cursors
and session/window inclusion and exclusion. Directional focus MUST use an adjacent
edge and prefer the previously focused neighbor. `undoable_for_secs` MUST control the
hold on closes up to 600 seconds. The old boolean request MUST remain usable.

### SRV-DIAG-001 — Runtime observations
`server.diagnostics` MUST report the running server's identity, counts, limits,
queues, Go runtime and timing. It MUST accept include, top and collect, tolerate
unknown section names and bound ranked lists. Optional process information MUST be
measured, not invented. `server status --diagnostics` MUST show these data in text
or as the diagnostics member of JSON. Ordinary status MUST avoid expensive sampling.

### CLI-PREVIEW-001 — CLI commands and endpoints
`block new FLAVOR [OPTIONS]` MUST accept inline JSON, stdin and @files and split the
chosen anchor with direction, ratio, label and focus options. It MUST return the new
block ID or the full split reply. A malformed explicit server address MUST fail
closed, `unix:/path` and `unix:///path` MUST address the same socket, and starting a
local server MUST inspect that instance. `skill show` MUST support an area and
`--full`. A command's `--skill` MUST be read-only. Host-aware completions MUST not
autostart a server.

### TREE-FILES-001 — Browser and viewer
The fs browser and file viewer MUST work as terminal blocks, accepting keys and
scripted methods, listing applicable actions, and supporting inspection, navigation,
filtering, selection, opening and reloading. The browser MUST persist its directory.
The viewer MUST support text, Markdown including MDX, JSON, tabular and hex views.
File operations MUST bound reads, reject special files before blocking and respect
the server's file access switch. Opening items MUST honor the selected index,
explicit handlers, placement and retry keys.

### TREE-UI-001 — Interactive blocks
Blocks with a terminal UI MUST expose usable capture, input, actions and a terminal
data stream to clients. A visible tunnel MUST show forwarding status. Keys and menus
MUST be derived from method metadata, respecting bindings, availability, checked
state, palette visibility and key repeats. Interactive prompts MUST finish on
completion or cancellation and support initial text and multiple selection.

### LUA-PREVIEW-001 — Lua environment
The script and configuration runtimes MUST provide the added JSON, UTF-8, numeric,
text, time, table, filesystem and command facilities with the appropriate context
restrictions. Executions MUST be bounded by their caller's context. Shell commands
MUST be reaped together with children when cancelled. Block handles MUST resolve the
requested session and distinguish a full ID from a local target.

### LUA-TYPE-001 — Custom blocks
Server configuration MUST support Lua block types with default method keys,
per-event key handling, state, draw, method calls and hints. The runtime MUST
isolate failures, reject obsolete declarations, limit background activity and
retain saved state across restore. Restart and reload MUST not leak live callbacks.

### OPS-PREVIEW-001 — Launch and status
Terminal creation MUST report an unusable shell before creating a dead pane.
Restoring a missing shell MUST fall back to the default. Program Resume MUST retain
the resolved program when available. Device-policy status MUST reflect the effective
configuration. Remote features MUST remain opt-in. Unsupported backends MUST never
claim success or silently use a different host.

### TREE-HOST-001 — Host placement

On a request naming a registered host, start a detached block on that
host and represent it in the requesting session with a distinct ID. Blocks
on the same remote server from a given session share a remote session.
Send keys, control calls and data to the remote block, preserving local
ownership and event IDs. Reject unknown, unreachable, disallowed and
self-referencing targets. A remote start MUST never fall back to local
execution. Host I/O MUST leave the session tree available. Closing a proxy
must retire its remote block and preserve blocks it does not manage.
Never replay commands on restore.

### CLI-OPEN-001 — App and browser hooks

An app launch is local, with an explicit app override and optional folder.
The open command sends URLs and file URLs to a selected app through its
declared client action, including the origin pane when known. A loopback
callback in a sign-in URL is passed as a forwarding request to that app.
Do not start a system browser on the server. Respect an existing BROWSER
and the server-wide opt-out. Neither help nor validation launches an app.

### MEDIA-BLOCK-001 — Session audio

Audio blocks report their role, backend, availability, any problem,
and their current owner. Creating or restoring a block MUST NOT itself
open any audio device. Streaming requires an owner and an explicit
request. The CLI accepts mono 16-bit PCM at 16000 Hz and WAV input in
that format. A recording starts only after a working output is available.
Missing drivers MUST leave the device unavailable. Audio support must
not install software or grant permissions during normal use.

### PLUG-PROCESS-001 — Block plugins declared as commands

Only an enabled command explicitly named in the server configuration can
start a process plugin. A configuration check is passive. The process
gets private control pipes, its settings and separate persistent and
scratch locations. It advertises its creators and methods after agreeing
on a supported revision. Dispatch keeps the caller and block identity,
matches each reply to its request and has a deadline. The server sends
ordered events about each block and maintains the same block IDs on
restart. Names, availability and program version are public. Arguments,
environment, settings and stream credentials MUST stay private.

No plugin process, socket or temporary directory should outlive a clean
server shutdown. A missing, crashed, slow or malformed plugin MUST NOT
block unrelated clients or replace a built-in creator. Invalid reloads
keep the last good configuration.

### NET-HELPER-001 — Custom outbound networks

A client selecting a custom scheme asks its local server to open a byte
stream through an installed network helper. The same address works in
the host list. The local server MUST check the endpoint and policy before
starting a helper and close existing connections when policy disables it.
A helper must be installed beside the server or in the per-user network
plugin directory. Do not select an arbitrary program from PATH. Forward
sign-in requirements and report network state without launching browsers.
A missing helper must not disable unrelated local server features.

### TREE-HANDLER-001 — File handler selection

Choose from flavors that declare an open method. An explicit flavor wins,
followed by configured handlers, exact MIME matches, broader matches and
fallbacks. A single-item handler gets the selected file and an index of zero.
The opener must still be in the window when the handler accepts the files.
A rejected candidate must leave no extra pane or detached block. The default
split follows the opener's longer pixel dimension.

### TREE-DROP-001 — Drag, drop and upload streams

External drops use a single-root TAR per requested data reference, including
a drop of one regular file. Preserve the advertised root name and the order
of a batch. A text item pastes its content, a file with a text MIME type
still transfers as a file. Legacy terminal download and upload tickets
continue to carry bare file bytes. A browser uses its current directory.
Incomplete streams must not become visible as completed files. A drag of a
folder includes its children. The server must not replace unrelated files.

### TREE-POINTER-001 — Pointer, paste and terminal cleanup

Browsers accept click selection, double-click open and wheel navigation
both through block events and through input from a terminal client. Prompt
pastes are text, not action shortcuts. A program click following a Shift
selection returns to the live pane. Clear also removes terminal images.
A non-shell panel must not expose the shell's reset or clear operations.

### RESUME-PATH-001 — Run the saved program

For a trusted bare name resolve an executable against the running
program's initial PATH, following RESUME-RULE-032. Retain the selected
absolute entry, including a symlink name. Expose it as `program_path`,
then check it at restore without consulting a new PATH. If the file
disappears, keep the interactive shell. Keep existing trust checks for a
reported path, for a launcher script with interpreter options and for
detect rules. An explicit replacement command, or a program whose
launcher has overwritten its argument list, cannot prove a file in
its working directory. Discard other environment values.

### PLUG-CATALOG-001 — Bounded discovery and lifecycle

A catalog reflects the current generation. A plugin restart that keeps
the same API may replace a process without invalidating the catalog.
Report running plugins and their creators. Drop the largest extension
entries first if the entire list would exceed the control limit. Keep
the core creators usable and the remaining entries in name order.
Closing an external program must remove its scratch area and close any
pending terminal streams.

### FWD-PANEL-001 — Traffic monitor

When viewed in a pane, each tunnel must show both ends, ownership and
the number of connections, plus upload and download history. Count the
actual bytes passed in each direction without storing their contents.
Retain totals after a connection closes and bound the sampled history.
A disconnection must preserve the existing relay and half-close behavior.

### TREE-STYLE-001 — Styled output in terminal panels

Give a JSON document distinct colors for keys, strings, numbers, booleans
and null. Show line numbers and a header where applicable. A Markdown or
MDX file is text with Markdown metadata. An image is rendered in color,
scaled to fit its pane without changing its aspect ratio. Cropping must
use terminal cells. Treat all characters read from files as inert text.

### LUA-STYLE-001 — Styled spans

A style accepts named, indexed and hexadecimal colors plus common text
attributes. Calling it creates a span. Frame printing accepts a sequence
of strings, numbers and spans and clips them to the region. A fill
applies a style to the region. Only attributes supplied by the renderer
may produce control codes. Configuration errors must stay in the plugin.

### OPS-STAGE-001 — Check a remote executable first

Nemo's Linux release archive has a static executable. A user-supplied
SSH install candidate may still require an unavailable loader. Verify it
on the target before replacing a working copy, leave no staged file,
and explain how to choose the static build on NixOS. Keep an existing
browser launcher unchanged.

### PLUG-IDLE-001 — Idle displays and saved state

An unopened panel needs no running terminal engine. Allocate it on first
use, retaining the configured engine, dimensions, theme and available
stream formats. Idle Lua animations should redraw about once per second
while a client watching an animation gets interactive updates. A change
to self.state from a timer must reach saved sessions without a key press
or another API call. Never save a frame as plugin state.

### PLUG-MOVE-001 — Current session and keys

A plugin callback after a window transfer must observe its destination,
even after fast successive moves and a plugin restart. A pending question
belongs to the old action. Refresh bindings on reload and use the latest
plugin definition after a restart. Moving a block must not wait on code
running in the plugin while the session tree is locked.

### PLUG-ACTION-001 — Actions in plug-in blocks

A client may invoke an extension action by its public name even when it
calls a method with a different name. The subprocess sees both names.
Return a non-null result from a block action alongside the list of client
actions. An explicit key override takes precedence over terminal input.
Send a running subprocess its effective bindings when they change and
again when it restores a block. Defaults still reach the terminal as
ordinary key events unless rebound.

### LUA-COMPAT-001 — Standard functions and dynamic calls

Date formatting uses the short weekday of the supplied time for %a.
The second argument of os.difftime defaults to zero. A method of
rex.session or rex.client is looked up on the server even when unknown
to the CLI. For a missing method, report the qualified name and, when
available, a close match from the server with the same scope. An
unscoped client call must ask for client_id. Preserve the ordinary
result and error convention of rex.call.

### PLUG-QUESTION-001 — Questions inside and outside an app

A block prompt supports an initial value and a list picker with filtering,
selection by Tab, or an optional free-text answer. Preserve item title,
subtitle and detail in the app and inline. Cancelling returns nil. Waiting
for a person to reply must not consume the Lua execution limit. Respect
the parent cancellation, the prompt limit and any remaining time for
the script. Do not retain prompts across reload, move or close.

### CLI-READY-001 — Startup supervision

When a detached local server exits before listening, explicit starts
and automatic startup should fail promptly. Check for a concurrent
server once more before returning an error. Reap an exited process
without blocking a command that has connected. Keep local launch
paths selected by the caller when clearing pane variables.

### LUA-SCOPE-001 — Session calls from the server configuration

An action or key function in the server configuration may inspect a
second session without subscribing its invoking client to it. Keep the
connection identity for methods requiring ownership. A direct client
request, a requested action's initial session and client-provided Lua
must still meet their attachment requirements.

### TREE-RECONNECT-001 — Reconnect a host session

Place blocks over an existing host definition, including one using
SSH. A dropped control channel invalidates that hop's streams. A new
request or new pane on the same host can reconnect, checking host
identity and restoring ownership of the original blocks. Do not retry
an in-flight write or create a substitute process. Closing a block
after a dropped link should still notify the peer when reachable.

### LUA-RETIRE-001 — Configuration generations

On reload keep the last good configuration if parsing fails. Discard
earlier failed loads, timers and reservations. Finish work that was
already running without blocking a new configuration. Stop an old
generation from responding to new events and release its Lua resources
as soon as its last run ends. Keep the references owned by each server.

### LUA-WIDGET-001 — Interactive Lua widgets

A field supports single-line text assignment, insertion and editing, and a
text view wraps, scrolls and can number its lines. A list uses one-based
item numbers, including at a clipped height. Resolve pointer coordinates
against the actual list or hint positions, even after drawing. Translate
the zero-based menu position to a Lua cell once. Reject incomplete points.
Treat widget text and styles as terminal data.

### LUA-WHEN-001 — Action availability and keys

An action returning false or nil from when is hidden unless a reason
is supplied. With a reason it remains visible, disabled, and reports
the reason when invoked. A key shared by several actions belongs to
the first visible one. The menu, hints, shortcuts and key dispatch
must agree. Preserve the category, checked state and palette flag.
Invalid menu coordinates are a bad request.

### LUA-BOUND-001 — Action arguments and shortcuts

Rebinding a key to a block action with arguments shall retain those arguments in the effective keymap, active shortcuts and execution. Unparameterized keys for the same action share a shortcut. Each parameterized key has its own entry. Declared method arguments are checked before entering Lua. Methods with no argument schema receive an empty table.

### LUA-BLOCKKEY-001 — Logical text keys for block actions

A block uses the Unicode character typed, including case, and canonical modifier names. A shifted letter is uppercase. A layout-dependent Shift plus punctuation in a block key declaration emits a warning and is skipped. Named keys and bindings keep their own spellings in the application and the block. Resolve configuration overrides only for the target action and retain case when removing one.

### TREE-OWNERKEY-001 — Per-client block bindings

client.keymap shall report block keys with the calling client’s own overrides. Each panel shall use the current owner’s overrides and release them on a change of owner. An independent query cannot change another client’s panel. Key handling should try an exact modified key before falling back to an unmodified named key.

### TERM-NU-001 — Nushell command launches and resume

Launching a command in the native Nu shell must retain literal strings, including boolean-like values, glob characters, empty arguments and newlines. Login and interactive requests use Nu’s login configuration. Program Resume must also use Nu syntax and keep the interactive shell alive. An unrecognized script named nu retains the existing direct-launch fallback.

### TREE-EXIT-001 — Focus on program exit

When an owned focused pane or window closes at program exit, restore the newest eligible focus. Without an owner use the neighboring pane or the tab at the removed position. Subscribing to the session alone does not count as owning that block.

### TERM-LOGIN-001 — Login profile after resume

Restoring an interactive sh shell backed by bash shall run the login profile on each launch, including a profile that enables automatic variable export. The resumed program must inherit the new login environment.

### TUI-PREVIEW-001 — Scope block controls to the focused block

A block-specific binding in client.keymap shall only match that block creator. A different creator must still receive its normal input. Both attachment modes preserve logical character case. The command palette filters block actions by creator and honors no_palette while retaining app actions.

### TUI-PANEL-001 — Attach to advertised terminal UIs

When session.view advertises terminal UI for a block, attach it like a shell, including resize, input and reconnect. Blocks with no terminal capability keep the text placeholder. When older servers omit UI metadata, keep the shell fallback.

### TUI-PROMPT-001 — Reply to server questions in the full terminal UI

An app connection receiving client_prompt_requested shall support text, single or multiple item selection, free text when allowed, and cancellation via client.reply. Do not steal focus from an existing prompt. Dismiss on client_prompt_ended, disconnection, session change or timeout. Never send replies on a replacement connection.

### LUA-CREATOR-001 — Method scope and blocks without a screen

Each plugin creator MUST advertise the union of its methods and one entry per
flavor. A call to a sibling's method MUST fail on a flavor that lacks it. A Lua
block without `draw` MUST omit the terminal UI and its built-in methods. It MAY
implement methods with terminal names if none of its creator's flavors has a
screen. Reject a conflicting declaration while retaining other valid flavors.
Reserve `menu` for the menu hook. An explicit `shortcuts` takes precedence over
generated help.

### PLUG-CREATE-001 — Start work before first display

A published or restored Lua block MUST run its create hook and timers before
the first display or method call. Opening the display later MUST NOT create
the block a second time. An idle block can delay VT allocation until the first
use of its terminal. A failed layout MUST NOT start Lua hooks.

### TREE-KEYSOURCE-001 — Distinguish terminal bytes and client bindings

Typed client keys use the client's assignment of action names and arguments.
Raw terminal input through `write` or `input` uses the block's own definitions.
A user binding to a command MUST NOT run because an unrelated script wrote the
same byte. An unowned block reports its default shortcuts. The owner supplies
the effective shortcuts while the block is owned.

### TERM-PANELMODE-001 — Screen keyboard modes

On the first active frame, a built-in interactive screen requests bracketed
paste, extended keyboard events and color-scheme notifications. Disable line
wrapping at the right edge. Mouse-aware panes also enable SGR mouse reports.
The native engine MUST encode key presses and releases under the active
keyboard protocol.

### TERM-KEYNAME-001 — Synthesize a named key

The CLI and terminal `input` MUST accept the single-key binding vocabulary,
including bracketed physical names. Synthesize US printable text on press
and repeat, including Shift and its consumed modifier where applicable.
A release MUST keep the physical key, unshifted code and modifiers with
empty text and consumed modifiers. Reject unknown names, sequences and modes.

### LUA-WEAK-001 — Weak keys and values

Lua tables with a `__mode` of `k`, `v` or `kv` MUST support collectible
keys and values. Numbers, strings and booleans remain ordinary entries.
Indexing, raw access, traversal, list operations and serialization MUST
see live entries. Preserve table identity when changing metatables.

### TREE-HELP-001 — Actionable shortcut list

The shortcut overlay MUST display the active actions and their current keys.
Selecting a row with a mouse MUST invoke the same action and arguments as
keyboard selection. A click outside the list MUST dismiss it without
activating the content behind it. The list MUST fit a resized screen.

### TREE-TOTAL-001 — Total number of blocks

Enforce the server-wide limit of 1024 live blocks in addition to window
and session limits. Count detached blocks and blocks retained for undo.
Reserve room for a complete layout before starting it, including while
waiting for a remote host or plugin. Releasing a failed reservation MUST
not consume capacity. Report that limit and creator counts in diagnostics.
Restoring an existing snapshot MUST NOT drop blocks to meet a new limit.

### TREE-RETIRE-001 — Close across a dropped acknowledgment

Keep a remote block registered while its close is in flight. If the
link fails, consult the same host and session once more. A close may
only target the same block if it is still listed. Leave unrelated
blocks and their session alone. Never reconnect for cleanup when
remote access has been revoked or the server is stopping.

### TERM-DEMAND-001 — macOS placeholder downloads

When the server is launched on macOS, enable on-demand materialization
for its process before restoring or creating terminals. Child processes
inherit this policy. No files need to be probed and no user or system
setting should be modified. Failure to request the policy is nonfatal.
Use native process measurements for diagnostics where available.

### TREE-NAV-001 — Lists, folders and archive members

Show the navigator for a collection by default when space permits.
Filtering matches names without changing the displayed document.
Selection moves through matching items only. An unavailable action
or movement beyond a boundary returns conflict. Folders and ZIP, tar
and gzipped tar files can be inspected one level deep. Opening a
member keeps its containing file and list available for return.
Remember the last member and read archives without extracting them.

### TREE-READ-001 — Interruptible directory navigation

A slow directory listing must not hold the panel lock. Expose
cancel_read while scanning, keep the previous directory and selection
on failure or cancellation, and discard late results. Preserve
symbolic link identity, avoid materializing placeholders on selection,
and copy the path to a special file instead of opening the file.
The command API checks required arguments independently of the
interactive prompts used for keyboard actions.

### TREE-HOSTFILES-001 — Transfer data through a remote block

A filesystem or terminal block on another host must support both
method-issued byte streams and the item references returned by drag
and drop. Keep tickets local to their issuing connection and bridge
each byte stream on the matching host. A transfer cannot move to
another peer on reconnect. Keep file access flags and block scope
in force, without taking terminal ownership to transfer a file.

### DATA-ISSUED-001 — Issued stream metadata

Emit issued_tickets in control responses that grant a data connection
for a preview request with forwarded_for. This flag only selects response
metadata. It never authenticates the caller or changes ownership or access.
Include the same ticket, data reference, subprotocol
when specified, expiry in milliseconds and decimal channel nonce used
in the data handshake. The block result remains unchanged. Grants stay
one-use and bound to their requesting principal and transport. Reports
must not be inferred from arbitrary plugin payloads.

### CLI-POLICY-001 — Unmanaged status and mixed clients

The server may omit an unmanaged default policy from server.status.
The CLI MUST display that default for preview servers even when it
connects to a different implementation. Respect explicit policy and
leave older status replies alone. Do not infer access from this
presentation default.

### SRV-UNIX-001 — Unix endpoint and program names

On a Unix socket, report the nonempty peer address supplied by the
kernel in the principal. This descriptive value does not participate
in authorisation. An unnamed Linux peer appears as `@`. On Linux,
identify a program status owner by the executable name when available,
including when reached through a symlink. Retain the process name fallback
when procfs restricts access.

### MEDIA-SILENT-001 — Speaker data and WAV duration

The Linux speaker MUST suppress wholly silent PCM buffers, preserve
silence within a nonempty audio buffer and relay short stereo buffers
without waiting for 20 ms of data. Recording time is a wall-clock limit.
Finalize the WAV header and displayed duration from received stereo samples.
A quiet stream can produce a 44-byte WAV file with no sample data.

### MEDIA-END-001 — Ending an idle speaker stream

Accept an empty binary message from the owner as an orderly end to a
speaker subscription, including before the first sample. Close normally
and stop the device reader. A positive payload is not speaker input.

### DATA-GUEST-001 — Ask the remote host for a direct data path

On an explicit `server.pairing.admit` request for a remote block, the
session server MUST check attachment, the device identifier, the target
and the remote-access and pairing policies. It MUST send only the
device identifier to the host running that block, over its authenticated
control connection, with the session server's own client ID for the caller
in `forwarded_for`. A value from an incoming frame MUST NOT select this
identity. Admission uses a bounded wait. The address in a successful
reply is for the calling client alone. Never save it or include it in
a log or an error. The only persisted host configuration is the one
the user supplied separately.

A local block or an incoming request on a host without a pairing service
MUST return `not_supported`. Refuse an incomplete target, an invalid device
ID or an untargeted request without forwarding metadata with `bad_request`.
A disabled policy takes precedence over contacting any host.
Keep the existing relay available when the host declines.

### DATA-GUEST-002 — Direct stream and relay fallback

After a successful admission, `data.connect` for that client and host
session MUST obtain the grant from the same peer with the same client ID.
Keep the attachment, ownership, file access and block checks of the
ordinary path. Check the returned issued-ticket metadata against the
request and the reply, including the reference, protocol, expiration
and channel nonce. Support either a direct connection at that host or
a relay of that same one-use grant. Never substitute another grant on
a retry or allow a peer to replace an existing ticket. Method-issued
file transfers keep the separate per-hop tickets of TREE-HOSTFILES-001.
Clear direct routing on detach, peer replacement or policy revocation.
The host owns guest authentication, idle expiry and direct streams.
