# 021 plan

How the terminal UI of `spec.md` is built. Every package here obeys ARCH-BOUNDARY-002: the UI reaches the
server only through the wire protocol.

## Packages

| Package | Holds | Imports from this module |
|---|---|---|
| `pkg/clientcore` | gains the session view model (moved from `internal/ghostty`) and a reconnecting session follower | proto, sockbuf |
| `internal/keyenc` | gains SGR mouse report decoding next to its key decoder | — |
| `internal/keymatch` | gains keymap fetching and the server side of performing a binding, now in `internal/cli/attach_keys.go`, so `attach -b` and the UI share them | keyenc, clientcore |
| `internal/vt` | gains read access to the screen for drawing: cells, cursor, dirty rows, mouse modes | — |
| `internal/tui/pane` | one pane: its data connection, its VT engine, input, resize, reconnect | clientcore, vt |
| `internal/tui/layout` | turns a session view and a terminal size into rectangles: tabs, sidebar, status bar, panes, borders, layers | clientcore |
| `internal/tui/draw` | composes a frame from the layout and the panes and writes the changes to the outer terminal | vt, layout |
| `internal/tui/input` | splits outer-terminal input into keys, pastes and mouse events and routes them | keyenc, keymatch |
| `internal/tui/finder` | the fuzzy finder behind the palette and the other pickers | — |
| `internal/tui/config` | loads `client.lua`, the format strings and client templates | — |
| `internal/tui/plugin` | client plugins: their Lua runtime, hooks and overlay panes | config |
| `internal/tui/state` | the per-server state file of TUI-STATE-002 | — |
| `internal/tui` | the UI itself: wires the above together, owns the event loop and the `ui.*` actions | all of the above |

Server-side pieces (`rex.template`, server plugins, `nemo plugin`) live in `internal/server`,
`internal/lua` and `internal/cli` as usual; the UI talks to them through actions and methods.

## Choices

- **Drawing.** `github.com/charmbracelet/ultraviolet`, already a dependency through the cvt engine,
  provides a cell buffer and a terminal renderer that sends only the changed cells, downgrades colours to
  what the outer terminal supports and handles the alternate screen. `internal/tui/draw` fills a
  `uv` buffer each frame and lets the renderer flush it, inside synchronized-output markers.
- **Reading a pane's screen.** `internal/vt` gets an interface for this. The cvt engine exposes its `uv`
  cells directly. The libghostty-vt engine uses libghostty-vt's render state API
  (`ghostty_render_state_*`), which reports dirty rows, so unchanged rows are not copied. Search and
  selection in scroll mode use libghostty-vt's search and selection APIs where present, and Go code over
  the cells for cvt.
- **Scrollback.** The data stream's snapshot carries only the screen (DATA-TERM-002). Entering scroll
  mode fetches the pane's history once with `block.method format` (vt, paged by `max_bytes`) into a
  second engine sized to the pane and freezes the view on it; output that arrives meanwhile is marked
  and shows when the mode ends. Panes that are never scrolled cost no history transfer.
- **The session.** A follower in `pkg/clientcore` keeps the latest `session.view` and the block list,
  refetching on `session_view_changed` and the tree events, and reconnects with the reconnect token
  (TUI-OPEN-003). The UI uses it; the Ghostty bridge, which today follows with its own loop and
  ends when the connection drops, moves onto it in T22b.
- **Keys.** The UI decodes input with `keyenc.Decoder`, asks for the kitty keyboard protocol at start, and
  routes keys through the shared router: client bindings first (from `client.lua`), then the server
  keymap (`client.keymap`), then the focused pane. Mouse reports are decoded by `keyenc` too.
- **Client Lua.** `client.lua` and client plugins run in a gopher-lua VM of the UI's own, with a small API
  (`ui.set`, `ui.bind`, `ui.format`, `ui.template`, `ui.on`, `ui.segment`, `ui.overlay`, `ui.call`). The
  server's `internal/lua` is not imported; shared helpers move to an allowed package if needed.
- **Actions.** UI actions are a table of name, description, argument schema and function. The UI declares
  them with `client.keymap` (`actions`), answers `client.perform` for them, and lists them in the palette
  together with the server's actions (`actions` from `client.keymap`).
- **Event loop.** One goroutine owns all UI state. Pane readers, the session follower, the input reader,
  signals, timers and plugins send it messages; it updates state and asks the drawer for a frame, at most
  once per refresh interval.
- **Rex servers.** The UI talks to nemo servers first. Against a Rex server, panes open
  `rex.data.terminal.v1`, whose snapshot only the libghostty-vt engine decodes (DEV-005); server
  templates and plugins are nemo's and are absent there, client ones still work.

## Testing

- Unit tests per package: layout geometry against golden rectangles, the finder's ranking, the config
  loader, the state file, the router, mouse decoding, the frame composer against golden cell grids.
- The UI runs against a fake outer terminal (a PTY whose output is fed to a VT engine), so tests type keys
  and check the screen as a user would see it. Conformance scenarios use the same harness against a real
  nemo server: open, split, focus, tabs, layers, scroll, copy, reconnect, reopen.
- Both engines run every drawing test (`make check` and `make ghostty-test`).
- `internal/tui/arch_test.go` keeps the boundary.
