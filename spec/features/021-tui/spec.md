# 021: the full-session terminal UI

Status: implemented. Source: nemo-extension (Rex 1.0.1 has no terminal UI; its apps play this role).

`nemo attach` without `-b` shows a whole session in the terminal it runs in: its windows as tabs, each
window's panes tiled with borders, floating layers on top, a status bar, and a command palette. It is the
roadmap's "Option A", and the first client built on the client core that the native apps will share
(phase 1). `nemo attach -b BLOCK` keeps its single-pane relay (013) unchanged.

Words used here: the **UI** is this client; the **outer terminal** is the terminal it runs in (Ghostty,
for example); a **pane** is a terminal block shown in a window; an **action** is anything the UI or the
server can do by name (KEY-ACTION-*, `rex.action`).

## Decisions taken

- Each pane's screen is kept by the UI: it opens the pane's terminal data stream (snapshot, then output)
  and feeds a VT engine of its own, libghostty-vt in a `-tags ghostty` build and cvt otherwise. The UI
  draws every pane from those engines into one frame for the outer terminal. The server never renders
  for it.
- Keys use the same binding engine as `nemo attach -b` and the Ghostty bridge (KEY-*). The UI's own
  bindings live in the client configuration file on the UI's machine; the server's init.lua keymap still
  applies after them (TUI-CFG-004).
- The UI is a client like a Rex app: it lists its actions in `client.keymap`, so `client.perform`,
  `nemo do` and other clients can drive it (CFG-PERFORM-*).
- The UI stays in this repository and ships in the `nemo` binary, but it is a client like any other: it
  lives in `internal/tui`, reaches the server only through the wire protocol, and may import only the
  client packages that ARCH-BOUNDARY-002 allows, which a test enforces. What it needs from `internal/cli`
  (the input decoding of ATTACH-KEYS-002, for example) moves to an allowed package first. Native apps,
  with their own toolchains, may live in another repository later and use the client core from here.

## Opening and closing

### TUI-OPEN-001: Opening
Verification: conformance
`nemo attach [-s SESSION]` with no `-b` opens the UI on SESSION. With no `-s`, and no session given by
`NEMO_SESSION`/`REX_SESSION`, it reopens the session it showed last on that server (TUI-STATE-001). If
there was none, it uses the most recently active session. With no session on the server at all, it creates one
from the default template (TUI-TPL-002). The UI attaches to the session, takes the outer terminal into
the alternate screen and raw mode, and draws the session.

### TUI-OPEN-002: Detaching and quitting
Verification: conformance
The `ui.detach` action ends the UI: it restores the outer terminal, ends its connection cleanly
(ATTACH-HUP-001) and exits 0. The session keeps running. SIGHUP and SIGTERM detach the same way. The UI
keeps no state that the server does not also have, except what TUI-STATE-002 saves.

### TUI-OPEN-003: Losing the server
Verification: conformance
When the connection drops, the UI shows that it is reconnecting and retries with its reconnect token
(SRV-CLIENT-005), keeping what is on screen. Once back, it reconciles the session tree and reopens the pane
streams. It never exits on its own while it can retry; `ui.detach` still works meanwhile.

### TUI-OPEN-004: Nesting
Verification: unit
Opening the UI from inside one of the panes it would show fails with an error that names the pane,
instead of showing the UI inside itself.

## Drawing the session

### TUI-LAYOUT-001: Windows as tabs
Verification: conformance
A tab bar lists the session's windows in order, with each window's label (or its position when it has
none), and marks the active one, windows with activity and windows with a bell. Creating, closing,
renaming, moving and focusing windows, by this UI or any other client, show on the next frame.

### TUI-LAYOUT-002: Tiled panes
Verification: conformance
The active window's layout is drawn as the server reports it (`session.view`), splits and ratios included,
with a one-cell border between panes. Each pane's grid gets the size of its rectangle, and the UI sends
that size to the server (RESIZE) whenever it changes. The focused pane's border is marked. A zoomed pane
fills the window, and the tab says that it is zoomed.

### TUI-LAYOUT-003: Floating layers
Verification: conformance
Floating layers (TREE-LAYER-*) are drawn above the tiled panes, in their stacking order, at their position
and size, with a border and their label. Raising, lowering, moving, resizing and closing layers from any
client show on the next frame. A layer larger than the window is clipped to it.

### TUI-LAYOUT-004: The status bar
Verification: unit
A status bar shows segments on its left and right: by default the session label, the focused pane's
label, its program status (OSC 7501, 011), the server's host when it is not this machine, and the time.
Which segments show, their order and their text are set by the configuration (TUI-CFG-002); plugins add
segments of their own (TUI-PLUG-003).

### TUI-LAYOUT-005: Other sessions
Verification: conformance
The UI shows one session at a time; the others are reached two ways. `ui.find_session` opens the finder
over every session on the server (TUI-PALETTE-002). A sidebar on the left lists the sessions, each with
its windows beneath it, marking the current session and window and any with activity, a bell or a
program status. Choosing a session or window there, by keys or a click, switches to it.
`ui.toggle_sidebar` shows and hides it, and `ui.focus_sidebar` moves the keys into it. The sidebar shows
by default, hides on its own while the outer terminal is narrower than a set width (by default 100
columns), and its width, side and contents are settings (TUI-CFG-001). Whether it was shown is kept with
the UI's state (TUI-STATE-002).

### TUI-RENDER-001: Pane contents
Verification: unit
A pane shows its VT engine's screen: text, colours (256 and RGB, downgraded when the outer terminal
reports fewer), attributes, wide characters and the cursor, with its shape, for the focused pane only.
Hyperlinks (OSC 8) are passed to the outer terminal. A pane's title, bell and notifications reach the tab
bar and the status bar instead of the outer terminal.

### TUI-RENDER-002: Frames
Verification: unit
The UI redraws only cells that changed since the last frame, wraps a frame in synchronized-output markers
when the outer terminal supports them, and draws at most once per refresh interval (default 16 ms) while
output keeps arriving. A pane that stops receiving output costs no CPU.

### TUI-RENDER-003: Outer terminal size
Verification: conformance
When the outer terminal is resized, the UI lays everything out again and resizes the panes. Below a
minimum size (by default 20×5), it shows only a message asking for more room.

### TUI-RENDER-004: Panes of a Rex server
Verification: unit
The UI asks `server.version` when it opens: a server whose reply has no `nemo_version` is a Rex server,
which serves only `rex.data.terminal.v1` (DATA-TERM-001). There each pane opens that stream: it restores
the first message, a native snapshot, into a libghostty-vt engine, then writes the output that follows to
it, and reads the stream's in-band events (DATA-TERM-004..006): `child_exited` ends the pane as exited
with its code, and `resize` gives a pane with no place on screen the block's size. Keys and sizes go to
the block with `block.method` `write` and `resize` on the control connection; `write` carries text, so
bytes that are not UTF-8 (an 8-bit meta key, a Latin-1 paste) reach a Rex block as U+FFFD. A
connection closed with 1013 is opened again for a fresh snapshot. A build without libghostty-vt (the
`ghostty` tag) cannot read the snapshot: such a pane is shown as lost, with a message saying so. Against
a nemo server the UI keeps `nemo.data.terminal.v1`. nemo-only methods (templates, finder sources,
plugin lists) that a Rex server lacks leave their lists empty.

### TUI-RENDER-005: Panes that are not terminals
Verification: unit
A window can hold blocks without a terminal UI, such as onboarding blocks (TREE-FLAVOR-001).
TUI-PANEL-001 covers terminal-capable browsers, viewers, plugins and monitors. A block without
a terminal UI opens no stream and shows the format `message.not_terminal`, one line of it per
line of the pane (by default the block's label, its flavor, and a line saying there is nothing to show).
Keys typed while it is focused go nowhere. It is split, focused, moved and closed like any pane.

## Keys and actions

### TUI-KEY-001: Routing
Verification: unit
Typed input is decoded as for `nemo attach -b` (ATTACH-KEYS-002) and matched against the keymap
(KEY-MATCH-*). Keys that no binding takes go to the focused pane as the bytes typed. Pastes go to the
focused pane whole and are never matched against bindings. The UI asks the outer terminal for the kitty
keyboard protocol when it is available, so that more combinations can be bound.

### TUI-KEY-002: Everything has an action
Verification: unit
Everything the UI can do is an action with a name in the `ui.` namespace (for example `ui.split_right`,
`ui.focus_left`, `ui.zoom`, `ui.new_tab`, `ui.rename_tab`, `ui.scroll_mode`, `ui.palette`,
`ui.detach`), listed by `client.keymap` with a description and argument schema. Each can get
a key or key sequence in the client configuration (TUI-CFG-001), run from the palette, or come from outside through `client.perform` or
`nemo do`. No behaviour is reachable only by a fixed key or only by the mouse.

### TUI-KEY-003: Default bindings
Verification: unit
The default bindings use keys that programs in a terminal practically never receive, so the UI needs no
prefix key: `super+…` (Cmd on macOS) and `ctrl+shift+…`, which reach the UI only through the kitty
keyboard protocol. The palette is `super+shift+p` and `ctrl+shift+p`. Where the outer terminal cannot
report those keys (no kitty protocol, or an ssh hop through a terminal that drops them), the UI says so
once and offers an optional prefix mode, off by default, that gives every default a prefix form. Since an
outer terminal may keep some of these keys for itself (Ghostty binds `super+shift+p`, `super+t`,
`super+d` and others), `nemo ghostty config` prints the lines that hand them to the UI, and the
documentation says the same for other terminals.

### TUI-PALETTE-001: The command palette
Verification: unit
`ui.palette` opens a fuzzy finder over every action that can run now, from the UI, the server, init.lua
and plugins. Each entry shows the action's description and the key bound to it, if any. Typing filters and
ranks the entries by fuzzy match. Recently used actions rank higher. Enter runs the chosen action, asking
for its arguments when it has any, and Escape closes the palette.

### TUI-PALETTE-002: Other finders
Verification: unit
The same finder picks sessions, windows, panes, templates and hosts (`ui.find_session`,
`ui.find_pane`, …). Plugins can open it with their own entries (TUI-PLUG-002).

## Scrollback and copying

### TUI-SCROLL-001: Scroll mode
Verification: conformance
`ui.scroll_mode` (also entered by scrolling up with the mouse) freezes the focused pane's view and lets
the keys move through its scrollback, by line, page and to the top or bottom, while output keeps arriving
below. The pane shows its position. Leaving the mode, or reaching the bottom, returns to the live screen.
The scrollback comes from the pane's VT engine, as much as the server kept (009).

### TUI-SCROLL-002: Search
Verification: unit
In scroll mode, a search finds text in the scrollback, forwards or backwards, highlighting each match and
moving to it.

### TUI-COPY-001: Selecting and copying
Verification: unit
In scroll mode, a selection can be started, extended by keys or mouse (by character, word, line or block)
and copied. Copying sends the text to the outer terminal's clipboard with OSC 52, and keeps it in the UI's
own buffer, which `ui.paste` pastes into the focused pane.

## Mouse

### TUI-MOUSE-001: The UI's mouse
Verification: unit
The UI asks the outer terminal for mouse reports. A click focuses the pane, tab or layer under it;
dragging a border resizes the split; dragging a layer's title moves it; the wheel scrolls (TUI-SCROLL-001);
dragging in a pane selects text (TUI-COPY-001). A double click on a tab renames it.

### TUI-MOUSE-002: Programs that want the mouse
Verification: unit
When the program in a pane has asked for mouse reports, clicks, drags and the wheel inside that pane go to
the program, with coordinates relative to the pane, in the encoding it asked for. Holding a modifier (by
default Shift) gives them to the UI instead.

## Coming back

### TUI-STATE-001: Reopening where it was
Verification: conformance
Closing and opening the UI again (detach, closed terminal, crashed UI, rebooted machine) brings back what
the user saw: the same server and session, the same active tab and focused pane, and, while the server
still has them, the same pane contents and scrollback. Sessions, windows, layouts and programs come back
from the server itself, including after a server restart (009, 010).

### TUI-STATE-002: What the UI keeps
Verification: unit
The UI keeps, per server, the last session shown and its reconnect token, plus its own view state that the
server does not hold: palette history, scroll-mode positions, the copy buffer (unless a setting leaves it out) and the per-tab state of
plugins that ask for it (TUI-PLUG-004). It saves them in a file under the state directory, written
atomically and readable only by the user, as they change. A missing or unreadable file means starting
fresh; it is never an error. The server lets a reconnect token take back a client that is still
connected, so the token is offered at start only when the UI that saved it did not end cleanly and its
process is gone: after a crash, never beside a UI that is still running. Two UIs on one server share its file; the
state saved last wins. Scroll mode comes back on its pane once the pane's stream is open, so that its
history is read at the pane's size.

## Configuration

### TUI-CFG-001: The client configuration file
Verification: unit
Everything about the client is set in one plain text file on the machine the UI runs on, which any editor
can change: `client.lua` in nemo's configuration directory (`NEMO_CONFIG_DIR`, else
`$XDG_CONFIG_HOME/nemo/`, else `~/.config/nemo/`). It holds the UI's key bindings and modes, colours and theme, border and separator
characters, the tab bar's and status bar's place and contents, the text formats (TUI-CFG-002), refresh
interval, minimum size, mouse and scroll behaviour, the palette's ranking, client templates and client
plugins. It is Lua, like init.lua, so it can compute values, but a file of plain assignments is enough.
The UI works with no such file, and `nemo config client` creates one listing every setting with its
default and a comment, commented out.

### TUI-CFG-002: Text and formats
Verification: unit
Every piece of text the UI shows on its own (tab labels, status segments, the palette's prompts, messages
such as "reconnecting") comes from a format string that the client configuration can replace, with
placeholders for the values it shows (for example `{session.label}`, `{pane.status}`, `{time:%H:%M}`). The
defaults are nemo's own English.

### TUI-CFG-003: Reloading and checking
Verification: unit
The UI reloads the client configuration when the file changes, and with `ui.reload_config`. A file with
an error is reported in the UI, naming the line, and the last good configuration stays in force. `nemo
config check --client` checks the file without a UI.

### TUI-CFG-004: Client and server configuration
Verification: unit
The server's init.lua keeps what belongs to the server and every client: server settings, server actions,
the keymap other clients use, server templates and server plugins. The UI's own bindings come from the
client file and are matched before the server's keymap; keys neither takes go to the pane
(TUI-KEY-001). The same client file serves every server the UI connects to, including servers on other
machines, which never see it.

## Templates

### TUI-TPL-001: Templates
Verification: unit
A template describes a tab or a whole session: its windows, each window's splits and ratios, and each
pane's command, working directory, environment and label. Templates may take arguments (for example a
project directory) that their fields use. A command given as one string is run by `sh -c`, and an
argument's value goes into it quoted as one word (so `ls {dir}`, not `ls "{dir}"`); in a command given
as a list, values go in as they are. Templates are declared in the client file, for this UI on every
server, or in init.lua (`rex.template{…}`), for every client of that server. The finder shows both,
marking which is which; a client template wins over a server one of the same name. The server lists
its templates with `nemo.template.list`, and Lua run against it (actions, `nemo do -e`) opens them with
`rex.template.new_session(NAME, ARGS, LABEL)` and `rex.template.new_tab(NAME, ARGS, SESSION)`.

### TUI-TPL-002: Creating from a template
Verification: conformance
`ui.new_tab_from` opens a tab in the current session from a template, and `ui.new_session_from` a new
session; both offer the templates in the finder when none is named. A template named `default`, when
there is one, is what a new tab or a new session gets. Server templates are also reachable from other
clients: `nemo new --template NAME` and `nemo do` (CLI).

### TUI-TPL-003: Applying a template to a tab
Verification: conformance
`ui.apply_template` lays out the current tab as a template says. Panes are matched to the template's
panes by label, then in order. A matched pane keeps its program and moves to its new place. A template
pane with no match is created with its command. A pane the template leaves out is kept, in a split at the
end, unless the action is given `close_extra = true`. The new layout is applied in one step, so other
clients see one change. Applying to a whole session does the same for each of its tabs, matched by label.
A session template given to `ui.apply_template` applies to the session: each of its tabs goes to the tab
of that label, else to the next tab left, and tabs it has beyond the session's open as new ones; tabs it
does not reach stay as they were. Moving panes in one step needs nemo's own server method
`nemo.window.apply_layout` (`{session_id, window_id, layout, close_blocks}`, where a leaf is a
`block_id` the window's tiled layer has or a new `block`, and every block of that layer must be placed
or listed in `close_blocks`, so a pane another client added meanwhile is never closed unseen); against
Rex the action says it cannot.

## Plugins

### TUI-PLUG-001: Server and client plugins
Verification: unit
There are two kinds of plugin, written in Lua against documented, versioned APIs. Each has a manifest
giving its name, version, kind and the API revision it needs.
- A **server plugin** runs in the server's Lua runtime like init.lua (015). It keeps running when every
  client is gone, and what it adds works from every client: the UI, `nemo attach -b`, the Ghostty bridge
  and the CLI.
- A **client plugin** runs inside the UI, in a Lua runtime of its own. It runs only while the UI does, and
  only in that UI, but can draw and react to every key and mouse event the UI sees.
A plugin may ship both parts, which talk through actions and events. A plugin is a directory named after
it, holding `plugin.json` (`name`, `version`, `description`, `kind`: server, client or both, `api`: the
revision it needs, `homepage`) and `server.lua` and/or `client.lua`. This nemo offers API revision 1.
docs/plugins.md is the author's guide.

### TUI-PLUG-002: What server plugins can add
Verification: unit
A server plugin can add actions (shown in every palette and bindable), key bindings and modes for other
clients, templates, event handlers (`rex.on`), finder sources and commands for `nemo do`. Its handlers run
on the server's events, unlike init.lua's (which do nothing, as in Rex), and call the API as the plugin,
which sees every session without attaching. Finder sources (`rex.finder{name, title, items}`) give
entries, each with the action that choosing it runs. The server lists its plugins, finder sources and
their entries with nemo's own `nemo.plugin.list`, `nemo.finder.list` and `nemo.finder.items`.

### TUI-PLUG-003: What client plugins can add
Verification: unit
A client plugin can add UI actions and bindings, status bar segments, tab decorations, finder sources and
pickers, handlers for UI events (focus, resize, tab changes, server events the UI receives), and overlay
panes: floating layers drawn by the plugin, as text with styles, that receive keys and mouse events while
focused. It can call the server API as the UI does. A server plugin hears no events while one of its handlers' API calls runs, so it is never handed the
events its own calls cause; a config reload never waits for running handlers under a lock. Plugin
directories may not hold symbolic links. Each client plugin runs on its own goroutine: the UI
draws what a plugin last gave (segments, decorations, overlay lines), so a slow plugin never holds up the
keys or the frame. `ui.find` opens a finder source, the client's or the server's; its entries run their
actions when chosen.

### TUI-PLUG-004: Isolation and limits
Verification: unit
Each plugin has its own namespace, so plugins cannot replace each other's actions, settings or state:
what plugin P declares is named `P.x` (actions, templates, finder sources) or `P-x` (modes); bindings
naming a bare action mean P's. A server plugin cannot set the server's settings, take bindings away or
declare hosts, and binds keys only to actions; init.lua's bindings and removals stand above its.
Plugins run with the limits of init.lua (DEV-018). A plugin that fails to load, or keeps failing, is
turned off and reported (by `config check` and in the UI), and everything else keeps working. A plugin can
keep state per session, per tab and across restarts in storage of its own; a client plugin's state is
saved with the UI's (TUI-STATE-002).

### TUI-PLUG-005: Installing plugins
Verification: conformance
A plugin is either a directory placed by hand under `plugins/NAME/` in the configuration directory (the
client's for client plugins, the server's for server plugins), or installed with `nemo plugin install
SOURCE`, where SOURCE is a git URL (with an optional tag or commit) or a tarball URL. `install` shows what
the plugin is and asks before installing, records the exact commit or checksum in a lock file next to the
plugins, and enables it in the right configuration. `nemo plugin ls`, `update [NAME]` (to the newest
version the source allows, recording the new pin), `remove NAME` and `enable`/`disable NAME` look after
them. A plugin whose files no longer match its pin is refused until it is updated or reinstalled.

## Changelog
- 2026-12-19: draft; the open questions settled (no prefix key, client.lua, plugins on both sides,
  templates, finder and sidebar, in this repository behind ARCH-BOUNDARY-002).
- 2026-12-20: implemented (tasks.md T1–T23); TUI-RENDER-004 added for Rex servers' panes. Everything is
  checked by tests except one thing, which still wants a check by hand: that Ghostty hands the UI the
  cmd keys it does not bind (`nemo ghostty config`).
- 2026-12-20: TUI-RENDER-005, for panes whose blocks are not terminals.
