# 021 tasks

Tests first in each task. Each task is one or a few commits, each reviewed.

## Foundations (shared with `attach -b`, the Ghostty bridge and the native apps)
- [x] T1 move the session view model from `internal/ghostty` to `pkg/clientcore` (bridge unchanged in
  behaviour)
- [x] T2 move keymap fetching and the server side of performing a binding from `internal/cli` to
  `internal/keymatch` (attach unchanged; the UI gets its own router in T9)
- [x] T3 `keyenc`: decode SGR mouse reports
- [x] T4 `vt`: screen read access for drawing (cells, cursor, dirty rows, mouse and paste modes), both
  engines, with the same golden tests
- [x] T5 `clientcore`: the session follower: latest view and blocks, refetch on events, reconnect with the
  token (TUI-OPEN-003)

## A UI you can use
- [x] T6 `tui/pane`: data connection, engine, input, resize, exit (TUI-RENDER-001)
- [x] T7 `tui/layout`: tabs, status bar, sidebar, tiled panes, borders, zoom, layers, minimum size
  (TUI-LAYOUT-001..005, TUI-RENDER-003)
- [x] T8 `tui/draw`: frame composition and flushing through ultraviolet, refresh interval, synchronized
  output (TUI-RENDER-002)
- [x] T9 `tui/input` and the `ui.*` actions for windows, panes, focus, zoom, layers; default bindings
  without a prefix; declared to the server (TUI-KEY-001..003)
- [x] T10 `nemo attach` without `-b`: open, detach, signals, nesting refused, reconnect
  (TUI-OPEN-001..004); the fake-terminal test harness and first scenarios
  - done: the kitty keyboard query at start and the one-time notice; still to do: the optional prefix
    mode for terminals that cannot report the default keys (TUI-KEY-003), with T14's settings
  - the harness is Go tests in `internal/tui` (a pipe for keys, a VT engine for the screen, an
    in-process server); txtar scenarios need a pty driver and come with T23
- [x] T11 mouse (TUI-MOUSE-001, -002)
  - the wheel over a pane that did not ask for the mouse sends arrow keys on the alternate screen; on
    the main screen it waits for scroll mode (T13), and so does selecting by dragging
  - a click on another session in the sidebar waits for session switching (T12)

## Finding and scrolling
- [x] T12 `tui/finder` and the palette; session, window, pane and template finders
  (TUI-PALETTE-001, -002)
  - done: the palette (UI and server actions, keys shown, recent first, required arguments asked
    for), `ui.find_session`, `ui.find_window`, `ui.find_pane`, `ui.switch_session`, switching
    sessions (`clientcore.Follower.Switch`) and the sidebar's keys
  - the template finder comes with templates (T17), the host finder with T22, plugin finders with
    T20
- [x] T13 scroll mode, search, selection and copy (TUI-SCROLL-001, -002, TUI-COPY-001)
  - the history is fetched once and frozen; output that arrives meanwhile is marked (+) and shows
    when the mode ends, rather than being fed in (the plan's first idea): the server's history and
    the live stream cannot be joined without the risk of rows shown twice
  - scroll mode's keys are bindings in the keymap mode `scroll` (exclusive), so every one can be
    rebound; `vt.Scroller` reads history rows on both engines
  - copying joins rows with newlines; soft-wrapped rows are not joined back yet

## Configuration and coming back
- [x] T14 `tui/config`: `client.lua`, settings, bindings, formats, reload, `config check --client`,
  `config client` (TUI-CFG-001..004)
  - the file writes to four checked tables (`settings`, `theme`, `formats`, `bind`) or calls
    `ui.set`, `ui.theme`, `ui.format`, `ui.bind`, `ui.unbind`; `ui.on`, `ui.segment`, `ui.overlay`,
    `ui.call` and `ui.template` come with plugins and templates (T17, T19-T21)
  - the binding notation moved from `internal/lua` to `pkg/clientcore` (`ParseBinding`) so the UI
    shares it; shifted symbols are written as the key with shift (`shift+4`), as in init.lua, so the
    scroll defaults `$` and `?` became `shift+4` and `shift+/`
  - the prefix mode (TUI-KEY-003) is `settings.prefix`: prefix then the default's key without cmd or
    ctrl+shift; the prefix twice sends it (`ui.send_prefix`)
  - action titles can be renamed (`formats["action.NAME"]`); descriptions stay nemo's
- [x] T15 `tui/state`: reopening where it was (TUI-STATE-001, -002)
  - One file per server under `STATE_DIR/tui/`, named by a hash of the address (or `label:NAME`),
    0600 in a 0700 directory, written by a goroutine that gathers changes within 200 ms. The loop
    compares the state after each message with what it last handed over.
  - Kept: session, reconnect token and the PID of the UI writing it, sidebar, palette history (100),
    copy buffer (up to 1 MiB, else not saved), scroll mode (pane, first line, cursor, search).
    `plugins` is in the format for T20.
  - Active tab, focus, layout and pane contents are the server's; nothing of them is saved.
  - Scroll mode is taken back after the first keymap, only on the pane that still has the focus;
    lines are counted from the top of the history, so new output does not move it.
  - The token is cleared on a clean end and skipped while the saving PID lives (SRV-CLIENT-005 takes
    back connected clients too).
- [x] T16 `nemo ghostty config`: the lines that free Ghostty's keys for the UI (TUI-KEY-003)
  - Asks `ghostty +list-keybinds --plain` (the bindings in effect, the user's config included) and
    prints `keybind = TRIGGER=unbind` for each first key of a UI binding outside modes that uses cmd
    or ctrl+shift (or ctrl+tab) and that Ghostty binds to an action. Without a Ghostty, or with
    `--all`, every such key. Ghostty's `+validate-config` accepts both outputs.
  - Not checked by hand yet: that Ghostty 1.4 then sends the unbound cmd keys to the program
    through the kitty protocol, which the UI turns on.

## Templates
- [x] T17 templates in `client.lua` and `rex.template` on the server; new tab and session from a
  template; `nemo new --template` (TUI-TPL-001, -002)
  - One model in `pkg/clientcore/template.go`: ParseTemplate reads the Lua declaration (as JSON-like
    values: a mixed table is an object keyed "1", "2"...), Expand fills `{arg}`, Layout writes the
    session.create / new_window layout (more than two panes in a split share evenly, by nesting),
    CreateSession and NewTabs make the calls, MergeTemplates puts client over server.
  - A tab template is `layout = NODE`; a session template `windows = { … }`. A pane is a table
    (command as a list or a string run by `/bin/sh -c`, cwd, env, label) or a string alone; `{}` is
    the login shell. Arguments: `args = { dir = "default", "required_name", x = { default=, description= } }`.
    Every `{name}` must be a declared argument, checked when the file loads.
  - Server: `nemo.template.list` (nemo-only, outside help.all); `rex.template{…}` declares,
    `rex.template.list/new_session/new_tab` work wherever API calls do.
  - UI: `ui.new_tab_from`, `ui.new_session_from` (finder when unnamed, a prompt per missing argument),
    `ui.new_tab` and the new `ui.new_session` (shift+cmd+n, ctrl+shift+n) use `default` when there is
    one (a new tab takes its first tab only), else a shell. Rex servers: client templates only.
  - CLI: `nemo new --template NAME [--arg K=V]...`; `nemo attach` on a server with no session starts
    from `default` when it needs no argument. A template's label names the session made from it.
- [x] T18 applying a template to a tab or session (TUI-TPL-003)
  - Server: `nemo.window.apply_layout` swaps a window's tiled layout in one revision (one
    session_view_changed); named blocks keep their programs, new ones start, left-out ones are refused
    unless listed in `close_blocks` (only the panes the client saw, so none is closed unseen). Floating layers stay. Refused requests change nothing.
  - clientcore: MatchPanes (label, then order), ApplyLayout (kept panes stacked at the right, sharing
    by count), ApplyToWindow (plus the tab's label), ApplyToSession (tabs by label, then order; extra
    template tabs open new).
  - UI: `ui.apply_template {template, args, close_extra}`, no default binding (the palette and the
    finder reach it).

## Plugins
- [x] T19 server plugins: manifest, namespace, loading, limits (TUI-PLUG-001, -002, -004)
  - `pkg/clientcore/plugins.go`: manifest, discovery, `plugins.lock` (source, ref, commit or tarball
    checksum, tree checksum, disabled), PluginTreeHash (paths, exec bit, bytes; .git skipped;
    symbolic links refused).
  - `internal/lua/plugins.go`: each enabled server plugin runs `server.lua` in a Lua state of its own
    after init.lua (also when init.lua is missing), with its limits; declarations are merged under the
    plugin's name, actions keep an owner and run in it. Three failures in a row turn a plugin off until
    the next load (a runtime diagnostic, sent with client.keymap's). `rex.storage` in
    STATE_DIR/plugins/NAME.json (1 MiB); handlers get events through a 256-deep queue each, dropped
    when full; a replaced config is retired (its handlers stop).
  - Server: handlers call the API through a per-plugin internal connection that watches all sessions
    and receives nothing. `config check` lists plugins.
- [x] T20 client plugins: runtime, hooks, segments, finder sources, overlays (TUI-PLUG-001, -003, -004)
  - `internal/tui/plugin`: a Manager of plugins, each a Lua state (client.lua's libraries) served by
    its own goroutine (sync for actions and finders, async for events, ticks, decorations, keys);
    loading within 2 s, each call within 10 s; three failures in a row turn one off (notice, its
    segments, decorations and overlays dropped). State per plugin (global, session:ID, window:ID)
    goes in state.File.Plugins, 256 KiB each.
  - UI: plugins load off the loop at start and with the configuration; their actions join u.acts
    (kept sorted: Find searches), their bindings go under client.lua's; keymap replies carry a
    request number so an older one never replaces a newer. Events: focus, tab, session, resize after
    each loop message, server events by type. Overlays are centred, stacked, and take keys and mouse
    (matching off while one is open). `ui.find` (ctrl+shift+g) lists client and server finder sources.
  - `config check --client` lists client plugins.
- [x] T21 `nemo plugin install|ls|update|remove|enable|disable` with the lock file (TUI-PLUG-005)
  - `internal/cli/plugin_cmd.go`. Server plugins go beside init.lua, client plugins beside client.lua,
    `both` to each (once when they are the same directory); `--dir` picks one.
  - git: `git clone --no-checkout`, then a detached checkout of the ref (a branch as origin/BRANCH);
    no hooks, no prompts, the ext and fd transports refused; `.git` is not copied. Tarballs: http(s),
    64 MiB, regular files and directories only, nothing outside the plugin, one top directory taken
    off. Files are staged in the plugins directory and renamed into place.
  - The lock entry: source, ref, commit or sha256, tree checksum, version; update keeps `disabled`.
  - Manifest text is shown with control characters blanked.

## Finishing
- [x] T22 Rex servers: `rex.data.terminal.v1` panes in the libghostty-vt build (TUI-RENDER-004)
  - `server.version` without `nemo_version` → panes open `rex.data.terminal.v1`
    (`clientcore.Conn.OpenRexTerminal`); `vt.RestoreNativeSnapshotWith` restores the snapshot with title
    and bell callbacks (a stub without the tag fails with `vt.ErrNoNativeSnapshots`); events are
    recognised by the ACCEPT nonce; input and size through `block.method`.
  - Tested against nemo's own server, which serves that stream for libghostty-vt blocks; no Rex app or
    server is driven by the tests. `make ghostty-test` now runs `internal/tui/...` too.
- [x] T22b the Ghostty bridge follows with the `clientcore` follower, so it survives a dropped connection
  (GHOSTTY-FOLLOW-002): `runGhostty` mirrors each view the follower publishes, reads surface sizes on
  its current connection, and reports reconnecting and reconnected on stderr; tested by cutting the
  connection with a proxy socket
- [x] T23 README, CHANGELOG, help text; mark the requirements implemented (every TUI-* requirement is
  covered by a test, spectrace)
