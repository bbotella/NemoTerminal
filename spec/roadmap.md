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
- [x] **007-terminal-io**: the data stream; `send` (`--submit` is absent from Rex 1.0.1; deferred), `send-key`, `capture`.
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
  handles, from the docs (Rex 1.0.1 lacks them: re-verify when it ships them); actions run concurrently, each in its own coroutine.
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

## Phase 0 status
Every feature above is implemented: its requirements have tests, and conformance passes against Rex 1.0.1
and nemo. Known open items, none blocking:
- No deviation is open: DEV-052 (block flavors) closed with 022, onboarding blocks.
  DEV-061 (the order of two mistakes in one request) is accepted. The
  ones left for later are DEV-025, DEV-026 and DEV-060. See `deviations.md`.
- To re-verify when the reference ships them: `rex.exec.session` and block handles (015 T8, T10), built from
  the docs.

## Remote hosts (019, 020)
Done: the `ssh://` transport, `server start`, the host list, `nemo hosts`, `-S LABEL`, `terminfo host`,
`server install` (here or `ssh://`), `cp`, and `forward new`/`ls`/`close`/`open`/`share`/`ssh-agent`. Left
for later: `-H` (blocks on another host's server) waits for a reference release that has it; the
terminal's file-drop methods (DEV-026) come with the first native app. See
`features/019-remote-hosts/tasks.md`.

## Later (not phase 0)
The Tailscale transport, the shared and login servers, device policy, the terminal's file-drop methods (DEV-026), `terminfo setup --system` (DEV-025), Windows, and
the rest of phase 1 (the native apps; the client core's first user, the terminal UI, is M5 above).
