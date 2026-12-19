# 021: the full-session terminal UI

Status: draft. Source: nemo-extension (Rex 1.0.1 has no terminal UI; its apps play this role).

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
- Keys go through the init.lua keymap (KEY-*), as for `nemo attach -b` and the Ghostty bridge: one keymap
  for every client. nemo's default keymap gains bindings for the UI's actions.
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
a key or key sequence in init.lua, run from the palette, or come from outside through `client.perform` or
`nemo do`. No behaviour is reachable only by a fixed key or only by the mouse.

### TUI-KEY-003: Default bindings
Verification: unit
nemo's default keymap binds the common actions behind a prefix (by default `ctrl+b`) and binds the
palette to `ctrl+shift+p` and `super+shift+p`. `rex.unbind` and `rex.bind` change any of them. Since some
outer terminals keep certain keys for themselves (Ghostty binds `super+shift+p` to its own palette, and
reports Cmd only through the kitty protocol), the documentation says how to free a key in the outer
terminal, and every default has a prefix form that works in any terminal.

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
server does not hold: palette history, scroll-mode positions, the copy buffer and the per-tab state of
plugins that ask for it (TUI-PLUG-004). It saves them in a file under the state directory, written
atomically and readable only by the user, as they change. A missing or unreadable file means starting
fresh; it is never an error.

## Configuration

### TUI-CFG-001: Everything in text
Verification: unit
The UI is configured in init.lua, like the rest of nemo, with settings under `ui.*` (`rex.set`, CFG-SET-*)
and reloaded with the rest of the config (`config reload`, `keymap_changed`): colours and theme, border and
separator characters, the tab bar's and status bar's place and format, refresh interval, minimum size,
mouse and scroll behaviour, and the palette's ranking. `nemo config check` checks them. No setting needs a
graphical editor or a file in another format.

### TUI-CFG-002: Text and formats
Verification: unit
Every piece of text the UI shows on its own (tab labels, status segments, the palette's prompts, messages
such as "reconnecting") comes from a format string that the configuration can replace, with placeholders
for the values it shows (for example `{session.label}`, `{pane.status}`, `{time:%H:%M}`). The defaults
are nemo's own English.

## Templates

### TUI-TPL-001: Templates
Verification: unit
A template, declared in init.lua (`rex.template{…}`), describes a tab or a whole session: its windows,
each window's splits and ratios, and each pane's command, working directory, environment and label.
Templates may take arguments (for example a project directory) that their fields use.

### TUI-TPL-002: Using templates
Verification: conformance
`ui.new_tab_from` opens a tab in the current session from a template, and `ui.new_session_from` a new
session; both offer the templates in the finder when none is named. A template named `default`, when
there is one, is what a new tab or a new session gets. Other clients reach templates too: `nemo new
--template NAME` and `nemo do` (CLI).

## Plugins

### TUI-PLUG-001: What a plugin is
Verification: unit
A plugin is a directory of Lua under the configuration directory (`plugins/NAME/init.lua`), or one named
by init.lua (`rex.plugin("NAME", {…options})`), with a manifest giving its name, version and the nemo
API revision it needs. It runs in the server's Lua runtime like init.lua (015), with its own namespace, so
plugins cannot replace each other's actions or settings. A plugin that fails to load is reported by
`config check` and in the UI, and the rest of the config still loads.

### TUI-PLUG-002: What plugins can add
Verification: unit
Through a documented, versioned API a plugin can add actions (which show in the palette and can be bound),
key bindings and modes, templates, event handlers (`rex.on`), finder sources, and commands for `nemo do`.
Anything a plugin adds works from every client that can use it: the UI, `nemo attach -b`, the Ghostty
bridge and the CLI.

### TUI-PLUG-003: Plugins in the UI
Verification: unit
A plugin can add status bar segments, tab decorations and pickers, and can draw an overlay pane: a
floating layer whose content the plugin writes, as text with styles, and whose keys it receives while it
is focused.

### TUI-PLUG-004: Plugin state and limits
Verification: unit
A plugin can keep state per session, per tab and across restarts in storage of its own. Plugins run with
the same limits as init.lua (DEV-018); a plugin that keeps failing is turned off and reported, and the
UI keeps working without it.

## Open questions

1. **"Fully configurable with texts."** This draft reads it as: every setting is in text config
   (init.lua), and every string the UI shows can be replaced (TUI-CFG-001, -002). Does it also mean
   localisation (whole translation files), or something else?
2. **Plugins: where they run.** This draft runs plugins in the server's Lua, so they work from every client
   and survive the UI closing, and gives them UI hooks (TUI-PLUG-003). The alternative is a Lua runtime in
   the UI itself: plugins could then draw more freely, but they would stop when the UI is closed and would
   not reach other clients. Should the UI also run plugin code of its own?
3. **Plugin distribution.** Is a directory under the config enough for v1, or should there be
   `nemo plugin install URL` (git or tarball) with pinned versions?
4. **Templates.** Should a template also be able to re-apply to an existing tab (relaying it out), or only
   create new tabs and sessions?
5. **The prefix.** `ctrl+b` matches tmux, so muscle memory works but nesting nemo in tmux clashes.
   Another default (`ctrl+a`, `ctrl+space`)?
6. **Several sessions at once.** This draft shows one session per UI and switches between them with
   the finder. Should sessions also show as a second row of tabs?
