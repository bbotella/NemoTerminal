# Changelog

Each release's section is also its notes on GitHub.

## Unreleased

- Support a personal Windows server and CLI on x64 and ARM64, including
  ConPTY, named pipes, local account identity, startup and machine policy.
- Add a separate, optional network helper. Use a dedicated Tailscale node,
  the local Tailscale daemon or an approved device. Support direct guest
  data streams for forwarded blocks. Mixed pairing with Rex requires a
  separately installed `rex-net-pair` executable.
- Add an optional macOS HAL driver for the virtual microphone and speaker,
  explicit installation and audio input permission checks.
- Wait for a complete upload stream before acknowledging a tar transfer.
  This fixes an intermittent `rex cp` failure in both release candidates.

See [platform setup and limitations](docs/platforms.md).

## 0.11.0-rc.1

The published candidate uses commit `c09364c`. The initial CI run stopped
before packaging. The tag moved to a test isolation fix, and all packages
were rebuilt. The earlier published [rc.2](https://github.com/bbotella/NemoTerminal/releases/tag/v0.11.0-rc.2)
has the same application source and is retained for existing downloads.
The two builds have different version strings and checksums. See
[the release notes](https://github.com/bbotella/NemoTerminal/releases/tag/v0.11.0-rc.1)
for compatibility and the known upload issue.

## 0.11.0-rc.2

This release candidate targets [Rex Server 1.1.0-preview.5](https://www.superlogical.com/rex/changelog?platform=server).
The [preview guide](https://github.com/bbotella/NemoTerminal/blob/v0.11.0-rc.2/docs/rex-preview.md)
includes a sample session, a remote pane and a custom Lua block. The stable release is 0.10.1.

The first candidate stopped during CI before packages were published. This version
isolates the network helper tests from the machine's configuration directory.
The application code is unchanged from the first candidate.

- Target Rex Server 1.1.0-preview.5 (revision 77). Older clients can still negotiate
  revision 31. Scripts that compare command output verbatim may need updates.
- Send input as one batch with `send --submit`, capture an area, and choose how long a
  closed item can be reopened. Improve focus when a program exits, shell startup, Program
  Resume, and handling of terminal colors, images and mouse gestures.
- Place blocks on registered hosts with `-H`. Add the file browser and viewer, file
  and text drops, MIME-based open handlers, a live tunnel monitor, and audio streams.
  Delegate guest data access to hosts with a pairing service on explicit request.
- Run custom Lua and process blocks with terminal views, action keys, menus and prompts.
  Add Lua libraries, state persistence and timer support. `nemo attach` displays
  terminal-backed blocks and handles questions from the server.
- Add server diagnostics, device policy reporting and enforcement, outbound network
  helpers, `app` and `open`, host completion, Nushell support and topic-based agent help.
  Check a staged server binary on a remote machine before replacing the installed one.

These builds support macOS on Apple Silicon and Linux on arm64 and amd64.
Audio devices require a PulseAudio-compatible server on Linux. Local pairing,
Tailscale integration, native macOS audio and Windows support are outside this RC.
See the [compatibility notes](https://github.com/bbotella/NemoTerminal/blob/v0.11.0-rc.2/spec/deviations.md)
for details. The macOS build has an ad hoc signature and is not notarized.

## 0.10.1

- Fixed a macOS bug that could reopen a pane in the wrong directory after a server restart.
  When a directory name contains a backslash or a control character such as a tab or newline,
  nemo now decodes the name printed by `lsof` when saving sessions and reporting the working
  directory through `block call process`. The fix applies to newly saved sessions.
- Clarified in the README what survives a server restart, how to copy files and why
  single-pane `nemo attach -b` requires a nemo server.

## 0.10.0

From a seventh outside compatibility report. The report came with patches, which are applied here after
review and verification against Rex 1.0.1. As the report describes them, they are based only on running
Rex as a black box through its CLI and API.

- Where focus goes after closing or detaching a pane, closing a layer or closing the active tab now
  follows one server-wide list of the 64 most recent pane visits, each with the session and tab where it
  happened, as Rex does. Typed input sent without naming a pane no longer goes to a different pane than
  Rex after these steps, including when panes or tabs move between sessions. Reading the session's view or
  focusing a pane counts as a visit; a selection made in the background does not.
- Closing a whole floating layer with nothing to go back to focuses the pane next to it, and a hidden
  layer is shown again when it is all that is left.
- `focus --direction` breaks a tie in distance towards the later pane with or without `--wrap`.
- Creation replies for an `idempotency_key` are kept for ten minutes and at most 1024 of them, as in Rex
  (they were kept 24 hours, 4096 at most).
- On macOS, saving the session looks up every terminal's directory in one go, so quitting with many
  terminals open is faster.

## 0.9.0

From a sixth, exhaustive outside compatibility report:

- Creation requests with an `idempotency_key` (`session.create`, `new_window`, `new_split`, `new_layer`,
  `new_block`) made again with the same key by the same user return the first result instead of making a
  second session, tab or pane, as in Rex. Calls made at the same time wait for the first one.
- Which pane a floating layer focuses when it is shown with `--focus` now follows what Rex remembers: a
  focus request, a zoom or a swap in the active tab makes a pane its layer's remembered one, while a pane
  that a move, a float or a swap brings in with the focus does not; with nothing remembered, the layer's
  first pane is focused. Typed input sent without naming a pane no longer goes to a different pane than Rex.
- Closing, detaching or moving away the focused pane goes back to the pane focused most recently across
  the whole session that is now in that tab, as in Rex. The first pane of a new session counts, and so does
  a pane swapped in from another tab, and switching to a tab counts its focused pane again; a tab made in the
  background or a pane handed the focus by a swap does not. Minimizing the focused pane's layer with no tiled
  pane left goes to the pane beside it, as Rex does.
- `focus --direction … --wrap` breaks a tie in distance towards the later pane, as Rex does.
- A pane moved or swapped into a floating layer of another tab keeps that tab's tiled zoom.
- Control of a pane goes back to the right client after a reconnect: an owner that comes back after another
  client took the pane waits next in line for it, and a client waiting in line keeps its place while its
  connection is lost.
- `format` in the `vt` format with `trim` leaves out the empty rows at the end, as Rex does.
- A relative program path (`./bin/tool`) is run as given, so a script sees it unchanged in `$0`.
- Candidates and completions with equal labels follow Rex: panes by session then creation, tabs by
  creation.

## 0.8.0

From a fifth outside compatibility report:

- A program named by an absolute path through a link (`/…/current/../tool`) starts again, as in Rex and
  0.6.0; only relative names must also exist at the cleaned path.
- Focusing a floating layer again after one of its panes was swapped out focuses its first pane, as Rex
  does, so typed input no longer goes to the pane that was swapped in.
- `focus_history.reverse` after moving a tab to another session matches Rex: a transfer records nothing
  (even with `--focus`); when the newest entry is no longer where its session's focus is, the walk replaces
  it with that focus first; and closing a tab records the session's focus even when it stays put.
- Candidates and completions with the same pane label come in the order the panes were made, wherever a
  swap or a detach has put them, as in Rex.

## 0.7.0

From a fourth, wider outside compatibility report:

- A `..` after a symbolic link in `--cwd` or in a relative program path goes up from where the link leads,
  as Rex does, so `-c current/..` no longer starts a program from the wrong directory.
- Moving a tab to another session activates the tab that takes its place (else the new last one) in the
  session it left, as Rex does, instead of the most recently used one.
- `focus_history.reverse` matches Rex in more cases: reading a session's view or describing one of its
  panes (as `capture` and `inspect` do) records that session's focus, and so do a pane move that takes
  the focus along and an undone close.
- Closing a floating layer focuses the pane that had focus most recently, showing its layer again if it
  was minimized, as closing a pane does in Rex.
- Undoing the close of a floating pane keeps the zoom of the tiled pane under it.
- A floating layer remembers its last focused pane across a restart, so bringing the layer back focuses
  that pane, as in Rex.
- `block call clear` leaves a scroll region and origin mode the program set in place, as Rex does, instead
  of resetting the region around the clear (DEV-030 no longer covers it).
- Ambiguous `target.resolve` candidates list every match of the first kind in `kinds`, then of the next, and completions
  whose labels differ only in case come in byte order (`EDIT`, `Edit`, `edit`), as in Rex.
- `block call reset` clears the program's status records, as a reset the program asks for does.
- Setting a split ratio, or a session, window or pane label, to the value it already has changes
  nothing: no new revision and no event.
- A program named through a link's `..` (`../src/tool` from `current`) must also exist at the cleaned
  path, else it does not start, as in Rex.
- Focusing the tab or pane that has the focus already records it in `focus_history`, as in Rex; nemo's own
  client no longer records a visit each time it follows a session's view.
- After a restart, focus that falls back to the tiled layer (closing the focused floating layer) goes to its
  last focused pane, and the order in which layers had focus is kept, as in Rex.
- After `block call clear` with a scroll region that does not start on row 1, the cursor ends on the
  region's top row when it was at or below it, as in Rex.
- Completions with the same pane label come in the order their tabs were made, across sessions, as in Rex.

## 0.6.0

Changes that can break a script:

- `--cwd` with a relative directory (`run -c demo`, `-c .`) is now sent as given and taken from the
  server's working directory, as Rex does, instead of from the directory the command ran in. A server
  the CLI starts on its own runs in your home directory. Pass `-c "$PWD/demo"` for the old meaning.

Other changes, from a third outside compatibility report:

- A relative command such as `./bin/tool` in a relative `--cwd` starts again (it failed in 0.5.0).
  `PWD` is the directory as given, and a `PWD` in `--env` no longer replaces it.
- Undoing the close of a window brings back its focused pane and its zooms, as Rex does, instead of
  focusing its first pane, so a command without a target reaches the same pane as before the close.
- After a restart, closing, detaching or minimizing a floating pane over a zoomed tiled pane goes back
  to the zoomed pane and keeps the zoom, as Rex does.
- `focus_history.reverse` goes back as Rex does: each pane is in the history once (a revisit moves it
  to the newest end), and going back starts from the pane focused now, so after a close, a minimize or
  a detach it no longer returns the pane already focused. The pane such a change moves the focus to is
  recorded.
- Moving focus by direction picks, among panes at the same distance, the one in front (a floating pane
  over a tiled one, the front floating pane over one behind it), as Rex does.
- A key whose Alt (Option) composed its text, such as Option+A giving `å`, sends that text instead of an
  Alt shortcut, also under the kitty protocol and modifyOtherKeys, as Rex does.
- Pasted text without bracketed paste turns each LF into CR, so CR LF arrives as two CRs, as under
  Rex.

## 0.5.0

Changes that can break a script:
- A command without a target can reach a different pane than before, since focus now moves as Rex
  moves it: closing the active window returns to the window used before it, `zoom --off PANE` focuses
  that pane, and closing, minimizing or moving the focused pane sends focus where Rex sends it.
- A working directory that does not exist no longer fails the request; the program starts in the home
  directory, as under Rex.

Other changes:
- A program started without a shell is found as Rex finds it, from a second outside compatibility
  report: a path such as `./bin/tool` from the pane's working directory, a bare name in the pane's own
  `PATH` (with `--env`), not the server's. `PWD` names the pane's working directory, and a working
  directory that does not exist starts the program in the home directory instead of failing.
- Programs can learn the pane's size in pixels, as under Rex: the PTY's window size carries the text area
  in pixels from the cell size clients give with `resize` (8×16 until one does), the emulator answers
  `CSI 14 t`, `CSI 16 t`, `CSI 18 t` and `CSI 19 t`, and mode 2048 reports give pixels too. A build
  without libghostty-vt answers `CSI 5 n` with `CSI 0 n`, as Rex does, instead of `CSI ? 0 n`.
- Focus and zoom follow Rex in more cases, so a `send` without a target reaches the pane Rex would pick:
  - Closing the active window, or its last pane, makes the previously active window active again, not
    the closed one's neighbour.
  - `zoom --off PANE` focuses that pane.
  - A window keeps a tiled zoom and a floating zoom apart, as Rex does: `tiled_zoomed_block_id` stays set
    while focus is on a floating pane, and the tiled zoom comes back when that pane closes. A pane moved
    or swapped between the tiled layer and a floating one loses its zoom, and a swap in an inactive
    window ends the zoom it moves focus away from. The terminal UI shows the zoomed pane under the
    floating layers while one of them has focus.
  - Where focus goes when it has to move matches Rex: closing the focused pane goes back to the newest
    focused pane left even when its layer is minimized, and shows that layer (else to the pane beside
    it); minimizing or closing the focused pane's layer goes back to the layer focused before it, on
    the pane focused there last; a focused pane moved to another window leaves focus on the pane before
    it in pane order, across layers.

## 0.4.0

Changes that can break a script:
- `send-key` and the API now encode keys as Rex does: `ctrl+[`, `ctrl+i`, `ctrl+m` and `ctrl+-` sent
  without text send nothing (send `escape`, `tab` and `enter` instead), Shift+Enter, Ctrl+Enter and
  Ctrl+Tab are no longer plain Enter and Tab, and modified F3 is `CSI 13 ; mods ~`.

Other changes:
- Focus and layers follow Rex more closely, from an outside compatibility report and further probing of
  Rex 1.0.1:
  - Closing the last shown pane of a window with minimized layers no longer leaves it without a focused
    pane, which made Rex's own client fail to attach; the newest focused hidden pane comes back.
  - A zoom, split, move or swap never leaves focus in a minimized layer: the layer is shown again.
  - Closing the focused pane focuses the newest focused pane left, not its sibling. A focused pane moved to
    another window leaves focus on the pane before it.
  - A split with `--focus=false` keeps the zoom; following a pane into another window ends a zoom there on
    another pane; a swap in an inactive window leaves focus in its place; moving a window's focused pane
    within it makes that window active.
- Keys reach programs as they do under Rex. The server encodes each key from the pane's own modes:
  application cursor keys, modifyOtherKeys and the kitty keyboard protocol (with key releases when the
  program asks for them), through libghostty-vt's encoder in release builds. The legacy encoding matches
  too: Shift+Enter, Ctrl+Enter and Ctrl+Tab are told apart from Enter and Tab, F13 to F20 work, and super
  counts as a modifier. A build without libghostty-vt has the legacy encoding only. `nemo attach` still
  types keys as before (Ctrl+[ is Escape), but `send-key` and the API follow Rex: `ctrl+[`, `ctrl+i`,
  `ctrl+m` and `ctrl+-` without text send nothing, so scripts should send `escape`, `tab` and `enter`.
  The `xterm-rex` terminfo entry gives modified F3 its new sequence (`CSI 13 ; mods ~`) and is now
  revision 2; run `nemo terminfo setup` again to install it.
- Mouse reports match Rex: under mode 1016 they give pixel positions (the cell's centre, from the cell
  size of the last resize), motion within the cell of the last report is not repeated, and a wheel event
  on both axes reports the vertical one only.
- Homebrew: `brew install bbotella/tap/nemo` installs nemo from the release archives, with bash, zsh
  and fish completions. The tap picks up each release by itself; `tools/release/formula.sh` writes the
  formula.
- Onboarding blocks (spec/features/022-onboarding): `session.new_block` and layouts make them, with their
  `state` and `set_step` methods and `step_changed` event, and they are kept across restarts. nemo now
  makes every block flavor Rex has, which closes the last open difference from Rex (DEV-052).
- fs and tunnel blocks can be placed in windows by layouts, not only made detached. An fs block in a
  window does not come back after a restart; its split gives way to the other side.
- `block_creator.list` and `help.all` list the fs, onboarding and tunnel creators too, and
  `session.describe_block` gives each block its own creator's methods and events instead of a
  terminal's.
- A terminal block asked for a method it does not have answers `method_not_found`, as Rex does; bad
  terminal options in a layout or in `session.new_block` fail with Rex's message.
- In the terminal UI, a pane whose block is not a terminal says what it is instead of showing as lost.

## 0.3.0

Changes that can break a script:
- `nemo attach` without `-b` now opens the terminal UI on the session instead of showing its focused pane;
  `nemo attach -b PANE` shows one pane as before.

Other changes:
- The terminal UI (spec/features/021-tui): tabs, tiled and floating panes, a session
  sidebar, a status bar, keys with no prefix (cmd and ctrl+shift, through the kitty keyboard protocol),
  every key an action that other clients can run with `client.perform`, and reconnection after a dropped
  connection.
- In the terminal UI: a command palette over every action, the UI's and the server's (ctrl+shift+p);
  finders for sessions, tabs and panes; switching sessions from the finder or the sidebar; the mouse
  (focus, tabs, the sidebar, resizing splits, moving floating panes, and reports for programs that ask,
  Shift keeping a click for the UI). Pasted text loses its ESC bytes, so it cannot end a bracketed
  paste or send sequences of its own.
- The terminal UI's own configuration, `client.lua` (in `$NEMO_CONFIG_DIR`, `$XDG_CONFIG_HOME/nemo` or
  `~/.config/nemo`): settings, theme, border characters, every text it writes, key bindings above the
  server's keymap (or taking defaults away), and `settings.prefix`, which gives each default binding a
  form after a prefix key. It is loaded again when saved and with `ui.reload_config`; a mistake is
  reported with its line and the configuration before stays. New commands: `nemo config client` and
  `nemo config check --client`. `print` in the file shows its last line in the status bar, and the check
  lists every line, rather than writing onto the screen.
- In the terminal UI: scroll mode over a pane's history (the wheel, ctrl+shift+h), with search,
  selection by character, word, line or block, by keys or by dragging, and copying to the clipboard
  (OSC 52) and to ctrl+shift+y. Its keys are bindings in the keymap mode `scroll`.
- The terminal UI comes back where it was: with no session named, `nemo attach` reopens the session
  it showed last on that server, and the sidebar, the palette's recent actions, the copy buffer and
  scroll mode return too. They are kept per server in the state directory (`tui/`), readable only by
  you; `settings.save_clip = false` leaves the copy buffer out. After a crash (not a closed terminal,
  which detaches cleanly) the UI also offers the server its reconnect token, taking back its client
  while the server still holds it.
- Templates: a tab or a whole session laid out in advance (splits and ratios, each pane's command,
  directory, environment and label, with `{arguments}`), declared in `client.lua` (`ui.template{…}`)
  or in init.lua (`rex.template{…}`, for every client of the server). In the terminal UI,
  `ui.new_tab_from` and `ui.new_session_from` pick one in a finder and ask for its arguments; a
  template named `default` is what new tabs and sessions get (new: `ui.new_session`, ctrl+shift+n).
  From the CLI: `nemo new --template NAME --arg KEY=VALUE`, and `rex.template.new_session` in Lua.
  `ui.apply_template` lays out the tab you are in (or, with a session template, the session) as a
  template says, in one step; the programs that are running keep running in their new places.
- Server plugins: a directory under `plugins/` next to init.lua, with a `plugin.json` manifest and
  a `server.lua` that adds actions, key bindings, modes, templates, finder sources and event
  handlers (`rex.on`, which run in plugins), all named under the plugin's name. Plugins keep values
  across restarts with `rex.storage`. One that fails to load, or fails three times in a row, is
  turned off and reported; `nemo config check` lists them. See docs/plugins.md.
- Client plugins: a `client.lua` in a plugin directory next to the UI's client.lua runs inside
  `nemo attach`. It can add actions and key bindings, status bar segments, tab decorations, finder
  sources, pickers, event handlers and overlays (floating panels that take keys and mouse), and keep
  state with the UI's. Each runs on its own thread, so a slow plugin never holds up typing or
  drawing. `ui.find` (ctrl+shift+g) opens finder sources from plugins and the server.
- `nemo plugin install SOURCE` installs a plugin from a git repository (optionally at a tag, branch or
  commit) or a tarball URL: it shows the manifest, asks, and records the exact commit or sha256 and a
  checksum of the files in `plugins.lock`. `nemo plugin ls`, `update [NAME]`, `remove NAME` and
  `enable`/`disable NAME` look after installed plugins.
- The terminal UI shows panes of a Rex server: it reads the stream Rex serves (`rex.data.terminal.v1`),
  in builds with libghostty-vt (the `ghostty` tag; other builds show such panes as lost and say why).
- `nemo ghostty` reconnects when its connection to the server drops, instead of exiting, and goes on
  mirroring the session.
- `nemo ghostty config` prints the lines for Ghostty's configuration that stop it acting on the keys
  the terminal UI is bound to (its defaults and `client.lua`), asking the installed Ghostty which ones it
  binds; `--all` lists every cmd and ctrl+shift key of the UI.
- In the terminal UI, resizing quickly can no longer leave a pane's program at an older size.
- A data stream's snapshot now sets the modes that decide how input is sent (cursor keys, mouse
  reports, focus reports, bracketed paste): a client attaching to a program that had set them, such as
  an editor, used to send it keys and clicks the program did not expect.
- A data stream's snapshot now sets the title too, so a client that attaches after the program set it
  (the terminal UI's tabs and status bar, `nemo attach -b`) shows it.
- When a block closes right after its program ended, its `rex.data.terminal.v1` connections now get the
  program's last output and `child_exited` before the close, instead of losing them.
- `nemo plugin` tells what loads a plugin again by the plugin's kind.

## 0.2.0

Servers on other machines over SSH, file copies and port forwards, and a faster server.

Changes that can break a script:
- `nemo server start [--json]` starts a background server unless one is running (CLI-START-001).
  `nemo server status` no longer starts a server when none is running; it fails, as Rex's does.
- `session.close_window` answers only `{revision}`, as Rex does; it used to add `window_id`.
- `session.zoom_block` with only a `window_id` no longer makes that window active, as in Rex.
- Requests that leave out required fields get Rex's answers: `validating input: … missing properties`
  for session methods, and Rex's own messages where its methods word them. Without a pane or window,
  `session.zoom_block` and `session.close_window` act on the active window, as in Rex (DEV-061,
  TREE-M-REQUIRED-001).

Other changes:
- Servers on other machines over SSH: `-S ssh://[USER@]HOST[:PORT][/SOCKET]` (or `NEMO_SERVER`) logs in
  with your own `ssh`, keys and configuration, starts your server there if none runs, and forwards a local
  socket to it. It works whether the far machine runs nemo or Rex (SSH-ADDR-001, SSH-FIND-001 to 003,
  SSH-FWD-001, SSH-ERR-001).
- The host list: `hosts.list`, `hosts.put` and `hosts.remove`, and `rex.host{…}` in init.lua, with Rex's
  checks, messages, order and hash; hosts are kept in `hosts.json` in the state directory, and every client
  hears `hosts_changed` when the list changes (HOSTS-*). Before, the list was always empty.
- `nemo cp [-r] SOURCE... DEST` copies files and directories to or from a server (`:path`, or `LABEL:path`
  for a host), through the fs blocks servers now offer (`session.new_block` with `com.superlogical.fs.fs`,
  `upload_begin`, `download_begin`, `rex.data.bytes.v1`). A copy lands whole or not at all; modes,
  times and links inside directories travel (020 FS-*, CP-*). A tar that tries to write through a link it made itself is refused, so a
  hostile server cannot place files outside the destination of a download.
- `nemo forward new -L/-R`, `forward ls` and `forward close` forward TCP ports and Unix sockets through a
  server, in either direction, and work with Rex servers and Rex's CLI alike. Servers now make tunnel blocks
  (`com.superlogical.tunnel.dial` and `.listen`, with `info` and `connection_requested`); they survive a
  restart, and a forward reconnects, or a new run takes over what a killed one left; `forward new` labels its
  client with the short host name, as Rex's does (020 FWD-*).
- `nemo forward open` and `forward share` make one forward from a URL, host:port or port, print where it
  listens, and (open) open the URL with `$BROWSER` or the system's handler; open can also find the port a
  terminal's program listens on (020 FWD-CLI-OPEN-*, FWD-CLI-SHARE-001). A `*` bind address is now
  labelled `0.0.0.0`, as Rex labels it.
- Every terminal's `SSH_AUTH_SOCK` is now a link of its own, under the runtime directory, that leads to the
  server's agent or to the session's agent tunnel (`ssh_agent` listen tunnels now work), and follows its
  window to another session. `nemo forward ssh-agent` lends this machine's agent to a session's terminals,
  replacing any agent forward the session had (020 FWD-AGENT-*, FWD-CLI-AGENT-*). An interrupted forward
  no longer warns that its own blocks were closed on the server.
- `nemo server install` makes systemd start the server at boot on Linux (`--user`: with your logins);
  `nemo server install ssh://HOST` copies this nemo (or `--binary`, the same version built for that
  machine) there, installs it the same way and adds the machine to your hosts. `server uninstall` undoes
  either (SRV-INSTALL-001 to 004, DEV-062).
- `nemo terminfo host install DESTINATION` compiles the xterm-rex entry on another machine over ssh and
  lists it, so the ssh guard stops downgrading TERM there; `terminfo host ls` and `forget` look after
  that list (TI-HOST-001 to 003).
- `nemo hosts` lists your hosts, and `hosts add`, `edit`, `remove` and `check` change and try them, on your
  home server (this machine's, or `NEMO_HOME`/`REX_HOME`); `-S LABEL` reaches a host by its label, trying
  its endpoints in turn (HOSTS-CLI-001 to 006).
- `target.complete` suggests sessions, windows, panes and clients by label, position or short ID, as Rex
  does (TREE-M-COMPLETE-001).
- Undoable closes: `block.close`, `session.close_window` and `session.destroy` with `undoable: true`
  hold what they close for 60 seconds, and `client.undo_close` brings it back where it was, as in Rex
  (TREE-UNDO-001 to 004).
- `client.perform` passes the request to the client it names, which answers with `client.reply`: the
  actions a client lists in `client.keymap` are kept, shown by `client.inspect` and enforced; each client
  takes its calls in order, with Rex's timeouts, limits and `client_performed` reports (CFG-PERFORM-001
  to 004). Before, every `client.perform` failed with `not_found`. `client.key` and `client.action` no
  longer hold up a connection's other requests while their Lua runs.
- Floating layers: `session.new_layer`, `close_layer`, `raise_layer`, `lower_layer`, `resize_layer`,
  `set_layer_state` and `float_block`, shown in the view and kept across restarts, as in Rex
  (TREE-LAYER-001 to 007). `session.detach_block` takes a pane out of its window and keeps it running
  (TREE-DETACH-001). With these and `client.reply`, nemo implements every Rex method outside the remote-host
  and Apple ones.
- Faster bulk transfers: `cp` and `forward` now move 1.8 to 2.2 GB/s, four times what they did, with a
  third of the CPU. Connections over a Unix socket get 512 KiB kernel buffers (macOS gives 8 KiB), and
  byte streams are read into reused buffers instead of a new one per message.
- Less CPU for terminal output. A program writing to a terminal usually writes a line at a time, and the
  server used to read each line on its own; it now waits a few microseconds after a short read so lines
  arrive together, waiting less when the writer is fast (TERM-VT-001), and its own scans of the output skip
  plain text instead of stepping through every byte. Printing 3M short lines costs the server 0.8 s of CPU
  instead of 4.6 s, and 86 MiB of base64 1.1 s instead of 2.0 s (libghostty-vt build).
- The server runs its Go code on at most four threads unless `GOMAXPROCS` says otherwise (SRV-PROCS-001).
  With a thread per core, idle threads spent more CPU looking for work than the work took. With 16
  clients calling at once it now answers about 53,000 requests a second instead of 39,000, and 32 busy
  terminals cost it about half the CPU. A response that nothing is waiting behind is written by the
  request loop itself, without a hand-off to the writer.
- Keys echo at once when typed back to back (key repeat, pastes): a terminal stream now holds output back
  only after a batch of 4 KiB or more, or after 16 small ones (or 4 KiB of them) within 2 ms, not after
  every batch (DATA-TERM-003). Back-to-back echoes took 2.5 ms; they take 0.2 ms.
- `client.undo_close` drops held panes whose programs ended during the hold, and goes on to the close before
  when nothing is left, as Rex does; an undoable `session.close_window` answers only the revision
  (TREE-UNDO-005).
- `block.event` with `"event": null` gets Rex's `event type is required` message.
- `session.help` gives a session's view of the API, in Rex's order and with its schemas (SRV-API-004).
- `target.resolve` refuses unknown and repeated kinds, reports a bad `context` ID with Rex's message, and
  ignores space around a query, as Rex does.

## 0.1.1

Changes that can break a script:
- A layout block must have a `flavor` (`com.superlogical.terminal.shell` for a terminal), as in Rex. nemo
  used to fill it in. The `nemo` CLI always sends one.
- A request that names a session in `session_id` is refused with `conflict` unless the caller is attached
  to that session, whatever the method, as in Rex.

Other changes:
- A malformed `session_id`, `before_session_id` or `to_session_id` is refused with Rex's `bad_request`
  messages, method by method. A well-formed ID of a session that doesn't exist is `session_not_found` for
  every method. Other spellings of a UUID (upper case, braces) are accepted (DEV-051).
- Layouts are checked in full before anything is created, with Rex's messages. An unknown flavor is
  `not_found`, and a split `ratio` of 0 means the default (TREE-M-LAYOUT-001).
- A socket path longer than the system allows is refused at once, naming its length and the limit,
  instead of after a 10-second retry (CLI-CONN-003).
- CI and the release also build and test on Linux arm64 (native runners).
- `target.resolve` needs at least one kind. `client.set_script` refuses a `session_id` and needs its
  `scripts`. `client.list` lists no clients for a session that doesn't exist.

## 0.1.0

The first release of nemo: a Rex-compatible terminal multiplexer server and CLI, written from a clean-room
spec and tested against Rex 1.0.1.

Binaries for macOS (Apple Silicon) and Linux (x86-64 and arm64, static) use the libghostty-vt terminal
engine. Each archive carries the binary, the licence, the notice and `THIRD_PARTY_LICENSES`, and
`SHA256SUMS` lists their checksums. See the README for installing them.

What works:

- Sessions, windows and panes in a background server, restored with their layout, working directories
  and scrollback after a restart; programs that report how to resume themselves are relaunched.
- Rex's CLI (`new`, `run`, `split`, `send`, `capture`, `wait`, `events`, `ls`, `move`, `zoom`, `kill`, ...),
  its control API (`rex.control.v1`), its Lua configuration (`init.lua`) and its environment variables.
- `nemo attach` shows a pane in the current terminal; `nemo ghostty` shows a session as Ghostty tabs and
  splits.
- The Rex Mac app (1.0.1) can use a nemo server: add it as a remote host by its socket path. Its sessions
  show in the sidebar, and you can open, type in, split and resize panes; the app owns the panes it shows.

Known differences from Rex, each with its reason, are listed in `spec/deviations.md`. The main ones:
- no SSH or remote servers;
- no host list;
- no file transfer;
- no `terminfo host`;
- `target.complete` and `client.undo_close` are missing.
