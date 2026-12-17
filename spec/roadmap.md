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
  `rex.set`, `config check|reload`, `keymap`. Key matching for typed input is deferred (DEV-020).
- [x] **013-attach** (K1): `nemo attach -b`, covering snapshot paint, scrollback replay, raw relay and
  resize. Key routing through `client.key` is deferred (DEV-020).
- [x] **014-ghostty-bridge** (G1): `nemo ghostty`, mirroring the layout and focus through AppleScript, with the
  mirror-state tests from L8. The live check on Ghostty (T4) waits for the Automation permission prompt to
  be approved by hand.

## M4: automation parity
- [x] **015-lua-scripts**: `nemo do`, `rex.on`/`rex.wait`, timers, `rex.exec`. `rex.exec.session` and block
  handles wait for a reference that has them (absent in Rex 1.0.1); actions run one at a time (DEV-014).
- [x] **016-agent-skill**: `nemo skill setup|status|remove|show`, plus the env var compatibility with
  `REX_*`.

## Phase 0 status
Every feature above is implemented: its requirements have tests, and conformance passes against Rex 1.0.1
and nemo. Known open items, none blocking:
- 014 T4: the live check on Ghostty needs the macOS Automation prompt approved by hand; until then 014 is
  implemented but not verified (validation.md §8).
- Deviations still open are listed in `deviations.md` (notably DEV-009, DEV-013, DEV-014, DEV-020).
- 015 T8 and T10 wait for a reference release that has `rex.exec.session` and block handles.

## Later (not phase 0)
SSH and Tailscale transports, the shared and login servers, device policy, forwards and `cp`, Windows, the
compositor TUI (Option A), and phase 1 onwards (client core and native apps).
