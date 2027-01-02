# nemo architecture

## Long-term shape
```
             ┌──────────── nemo server (Go) ────────────┐
 programs ◀─▶│ PTY ─▶ VT state (libghostty-vt) ─▶ scrollback │
             │ session tree · persistence · Lua · events  │
             │ control RPC (JSON) · data stream (raw VT)  │
             └──────▲──────────────────▲───────────────────┘
                    │ unix / named pipe / SSH / Tailscale
   ┌────────────────┼──────────────┬───────────────────────────┐
 nemo CLI     nemo attach      nemo ghostty bridge      (later) native apps:
 (scripts,    (single-pane     (mirrors the layout       Go client core +
  agents)      relay)           into Ghostty)            libghostty-vt + native UI
```
The native apps follow the Tailscale model: a shared Go **client core** compiled as a C library, plus a
native UI per platform (Swift on macOS and iOS, GTK4 on Linux, our own renderer on Windows). Phases:
0 server and CLI → 1 client core → 2 macOS → 3 iOS → 4 Linux → 5 Windows.

## Original phase 0 scope
In scope:
- The server: PTYs, VT state, sessions/windows/blocks/layout, control API, events, data stream,
  persistence and restore, OSC 7501/7577, Lua config (`init.lua`), and the local Unix socket transport.
- The CLI: the core command set listed in `roadmap.md`.
- **Ghostty as the window manager (Option B)**:
  - `nemo attach -b BLOCK` is a thin single-pane relay running inside one Ghostty split.
  - `nemo ghostty` is a macOS bridge that mirrors server layout changes into Ghostty windows, tabs and
    splits through Ghostty's AppleScript dictionary (Ghostty ≥ 1.3).

Later features include the full-session terminal UI, file transfers,
forwarding, device policy and audio blocks. [Feature 024](features/024-platforms/spec.md)
adds the Windows server and CLI, a supervised network helper for Tailscale
and pairing, and an optional macOS HAL bundle. The account login server,
multi-user hosting and native graphical clients are separate work.

## Option B data flow
```
Ghostty split ──runs──▶ nemo attach -b block:… ──data stream──▶ server block
     ▲   keys/resize ─────────────┘                     │
     │                                                  │ events (window/block created, closed, focus…)
     └──── AppleScript (new tab / split / focus / close) ◀── nemo ghostty (bridge, subscribed to events)
```
- **Attach** puts its tty in raw mode. On connect it paints the block's snapshot, then optionally replays
  scrollback into Ghostty's own scrollback. After that it relays bytes both ways and reports size changes.
  When its split closes, it receives SIGHUP and detaches (`ARCH-ATTACH-001`).
- **Key handling (spike K1):** attach enables the kitty keyboard protocol so that keys arrive with their
  full modifiers. It routes them through `client.key`, so Lua bindings and nemo actions get the first
  chance, matching Rex. Ghostty's own Cmd-key bindings stay with Ghostty.
- **Bridge:** keeps a map from nemo window to Ghostty tab and from nemo block to Ghostty terminal
  (Ghostty IDs are stable). It applies server events as AppleScript calls. Split ratios are approximated
  with `perform action` resize steps. This is a recorded deviation: layouts are mirrored only roughly.
- The mirroring is one-way: tabs and splits created directly in Ghostty are unknown to the server. Users
  bind keys to nemo actions instead.

## ARCH-BOUNDARY-001: client packages stay independent of the server
Verification: unit
`pkg/proto` and `pkg/clientcore`, and every package they import from this module, MUST NOT import
`internal/server`, `internal/vt`, `internal/persist` or `internal/lua`. A test walks the
import graph and fails if they do.

## ARCH-BOUNDARY-002: the terminal UI is a client
Verification: unit
`internal/tui` and the packages under it, and every package they import from this module, MAY import only
`pkg/…`, `internal/tui/…`, `internal/vt` (with `third_party/cvt`), `internal/keymatch`, `internal/keyenc`
and `internal/sockbuf`. The terminal UI reaches the server only through the wire protocol, like any
other client, and the code it does not need for drawing can move to the client core used by the native
apps. A test lists the UI's dependencies, for builds with and without the `ghostty` tag, and fails on any
other package of this module. A package the UI comes to need is moved to the allowed set, or below
`pkg/`, not added to the list for convenience.

## ARCH-ATTACH-001: detaching never closes a block
Verification: conformance
When `nemo attach` exits for any reason (SIGHUP, the Ghostty split closing, connection loss), the block it
showed MUST keep running on the server.

## Go module layout (proposed)
| Package | Role | May import |
|---|---|---|
| `cmd/nemo` | Entry point for the server, CLI, attach and bridge | everything |
| `cmd/nemo-net` | Network helper, one transport per supervised process | localipc, proto, netconfig, privatefile, supported transport libraries |
| `internal/mesh` | Identity, admission, revocation, invitations and managed connections | blockplugin, privatefile, proto |
| `internal/coreaudio` | Local validation, install and control of the optional macOS audio bundle | OS interfaces |
| `platform/macos/NemoAudio` | Core Audio plug-in, out-of-process PCM adapter and validation clients | macOS frameworks |
| `internal/server` | Session tree, RPC dispatch, events, limits; Unix PTY and Windows ConPTY management | vt, keyenc, persist, osc, lua, proto, clientcore (for `Endpoint` only) |
| `internal/keyenc` | Key events to terminal input bytes | — |
| `internal/terminfo` | The `xterm-rex` entry, the pane TERM decision, `terminfo setup`/`remove`/`status` | — |
| `internal/vt` | `Terminal` interface; `ghostty` (cgo) and fallback implementations | — |
| `internal/osc` | OSC 7501/7577 parsers and validators (pure, fuzzed) | — |
| `internal/persist` | Snapshot store, versioned format | — |
| `internal/lua` | Lua 5.1 VM host, `rex`/`nemo` global tables | proto |
| `pkg/proto` | Wire types generated from `spec/api`, envelope, data-stream framing | — |
| `pkg/clientcore` | Connection, target resolution, keymap engine, actions, the session view model and its follower. **No server imports.** | proto, localipc, sockbuf |
| `internal/sockbuf` | Kernel buffer sizes for Unix connections | — |
| `internal/cli` | Commands generated from `spec/cli/commands.yaml` | clientcore, terminfo |
| `internal/attach` | Single-pane relay | clientcore |
| `internal/ghostty` | AppleScript bridge; builds on every platform, `nemo ghostty` refuses to run off macOS | clientcore |
| `internal/tui` | The full-session terminal UI (021) | proto, clientcore, vt, keymatch, keyenc, sockbuf (ARCH-BOUNDARY-002) |

## Spikes before feature specs are finalised
| ID | Question | Settled by |
|---|---|---|
| S1 | Control RPC envelope and framing on the Unix socket | Black-box observation of the reference Rex: connect as a client and record the hello and replies |
| S2 | Data stream framing (`/api/data`, `rex.data.terminal.v1`) | Same as S1 |
| S3 | Is libghostty-vt usable from cgo for headless state, snapshot and capture? Compare with a pure-Go VT | Prototype plus capture golden tests |
| K1 | Do unbound Cmd/Super keys reach attach under the kitty protocol inside Ghostty? | Prototype in Ghostty 1.4 |
| G1 | Can AppleScript mirror a layout quickly enough (latency, flicker), and are ratios good enough? | Prototype bridge |

Outcomes:
- **S1** (done): `protocols/control-rpc.md`.
- **S2** (done): `protocols/data-stream.md`. nemo implements the binary ticket handshake as observed. The
  reference terminal subprotocol carries libghostty-vt's own snapshot format, so nemo uses its own
  `nemo.data.terminal.v1` until it adopts libghostty-vt (DEV-005).
- **S3** (done): phase 0 uses `charm.land/cvt` (pure Go, Apache-2.0) behind `internal/vt.Terminal`.
  libghostty-vt needs Zig and cgo and arrives with the phase 1 client core; the interface keeps the swap
  local. nemo carries cvt in `third_party/cvt`, as a package of its own module, with a patch (listed at the top of its `wrap.go`) that
  records soft wraps and reflows the main screen on resize, which upstream cvt does not do (DEV-003).
  A second round prototyped a libghostty-vt engine behind the opt-in `ghostty` build tag; its findings,
  measurements and the proposed migration are in `architecture/libghostty-vt.md`.
