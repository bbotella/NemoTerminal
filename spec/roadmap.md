# nemo phase 0 roadmap

Each feature follows the specify → plan → tasks → implement loop in `features/NNN-name/`, except
pure-protocol features, whose spec is their `protocols/` file (see `README.md`, "Per-feature workflow").
The validation infrastructure is built first, so every later feature starts by writing failing tests.

## M0: validation foundation
- [x] **000-harness**: the isolated reference-Rex runner, the testscript setup running against
  nemo and Rex, the normaliser, golden record/check, `tools/spectrace`, `tools/rexschema` and
  `tools/sockproxy`, plus `spec/deviations.md`.
- [x] **001-osc7501**: Program Status protocol parser, record store and limits (pure package with
  test vectors and fuzzing).
- [x] **002-osc7577**: Program Resume protocol parser, MAC/time validation and record store (pure package
  with test vectors and fuzzing).
- [x] **003-wire-spikes** (S1, S2): writes `protocols/control-rpc.md` and `protocols/data-stream.md` from
  observed Rex traffic.
- [x] **004-vt-engine** (S3): chooses the VT engine and writes the `TERM-*` requirements for capture and
  snapshot.

## M1: a headless multiplexer agents can use
- [x] **005-server-core**: `server run|start|stop|status`, the Unix socket, hello, limits, and
  `help.all`/`api list|describe|call`.
- [x] **006-session-tree**: sessions, windows, blocks and layout; targeting rules; labels; `new`, `ls`,
  `kill`, `session *`, `window *`, `run`, `split`, `focus`, `zoom`, `whoami`.
- [x] **007-terminal-io**: the data stream; `send` (including `--submit` in 023), `send-key`, `capture`.
- [x] **008-events-wait**: the event bus with gap-free `seq`; `events --json`; `wait`; `run --wait`.

## M2: survives restarts
- [x] **009-persistence**: snapshot store and restore of the tree, labels, cwd and scrollback policy.
- [x] **010-resume**: OSC 7577 integration, resume rules (`resume.*` settings, `rex.match.*`), and safe
  relaunch.
- [x] **011-status**: OSC 7501 integration, so that status shows in `ls`, inspect output and events.

## M3: daily driver inside Ghostty (Option B)
- [x] **012-config-lua**: `init.lua` loading, `rex.bind`/`unbind`, sequences, modes, `rex.action`,
  `rex.set`, `config check|reload`, `keymap`.
- [x] **013-attach** (K1): `nemo attach -b`, covering snapshot paint, scrollback replay, raw relay and
  resize. Typed keys are matched against the keymap and routed through `client.key`.
- [x] **014-ghostty-bridge** (G1): `nemo ghostty`, mirroring the layout and focus through AppleScript, with the
  mirror-state tests from L8, checked live on Ghostty 1.4 (T4), split ratios included.

## M4: automation parity
- [x] **015-lua-scripts**: `nemo do`, `rex.on`/`rex.wait`, timers, `rex.exec`. `rex.exec.session` and block
  handles have now been exercised against the preview server. Actions run concurrently in their own coroutines.
- [x] **016-agent-skill**: `nemo skill setup|status|remove|show`, plus the env var compatibility with
  `REX_*`.
- [x] **017-layout-ops**: `move`, `swap`, `focus` (blocks, windows, directions), `window move`, `session move`,
  and the matching control methods.
- [x] **018-terminfo**: `nemo terminfo status|setup|remove|show`, nemo's own `xterm-rex` entry, and the TERM
  a new pane gets.
- [x] **022-onboarding**: onboarding blocks, and every block flavor placed in windows as well as detached
  (DEV-052).

## M5: a full-session terminal UI (Option A)
- [x] **021-tui**: `nemo attach` without `-b`: the whole session in one terminal, drawn from the
  client's own VT engines, with tabs, splits, floating layers, scrollback and copy, mouse, a command
  palette, templates, plugins and text configuration. It is a client of the server, kept apart by
  ARCH-BOUNDARY-002, and the first user of the client core the native apps will share.

## M6 — Rex Server preview
- [x] **[023-rex-preview](features/023-rex-preview/spec.md)** covers the server changes
  through 1.1.0-preview.5, API revision 77. These include terminal input batches, file UI,
  remote placement and reconnect, Lua and process blocks, device policy, outbound network
  helpers, audio streams and new CLI and TUI behavior.

## M7 — Platforms
- [x] **[024-platforms](features/024-platforms/spec.md)** adds the Windows
  personal server and CLI, dedicated and host Tailscale nodes, pairing and
  guest admission, and the optional macOS HAL bundle. See
  [setup and limitations](../docs/platforms.md).

## Remote hosts (019, 020, 023, 024)
The SSH transport supports host labels, `-S`, `terminfo host`, `server install`, `cp`,
and `forward`. A block can use `-H` independently of the connection to the session.
Clients can browse and move files through a browser pane or a terminal. See
[the preview guide](../docs/rex-preview.md) for examples.

## Later
See [deviations.md](deviations.md) for platform and protocol differences. Outstanding
work includes machine-wide terminfo management, inbound custom network helpers,
an Apple file access broker and the native graphical clients.
