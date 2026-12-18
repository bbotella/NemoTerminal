# 013: nemo attach

Status: implemented. Source: nemo-choice (Rex 1.0.1 has no attach command; its apps play this role).

`nemo attach` shows one block in the terminal it runs in. It is the unit of Option B: the Ghostty bridge
(014) runs one attach per Ghostty split.

### ATTACH-OPEN-001: Opening
Verification: conformance
`nemo attach [-s SESSION] [-b BLOCK]` resolves the block as the other block commands do, attaches to the
session, gets a ticket and opens a `nemo.data.terminal.v1` data connection (DATA-HS-001). It then puts its
own terminal in raw mode, sends its size (RESIZE) and paints the SNAPSHOT.

### ATTACH-RELAY-001: Relay
Verification: conformance
OUTPUT bytes are written to the terminal unchanged and in order. While the keymap has no bindings, bytes
typed are sent as INPUT unchanged, so the program sees exactly what the outer terminal encodes (keys,
paste, mouse). With bindings, typed input goes through key routing (ATTACH-KEYS-001); whatever it lets
through is still sent as the bytes typed. A window size change (SIGWINCH) sends RESIZE.

### ATTACH-DETACH-001: Detaching
Verification: conformance
Ctrl-] (0x1d) detaches: bytes typed before it in the same read are still sent; the terminal mode is
restored; attach exits 0. End of input, a lost connection and SIGHUP also end attach. The block keeps
running in every case (ARCH-ATTACH-001).

### ATTACH-EXIT-001: Program exit
Verification: conformance
When the program exits, the server sends EXIT; attach restores the terminal and exits with the
program's status (0, or N with `Error: exit status N`). A block that stays open after its program ends
(`--keep-open`) sends EXIT too.

### ATTACH-HUP-001: Hang-up
Verification: unit
Source: live check on Ghostty 1.4 (014 T4). When `nemo attach` gets SIGHUP (its terminal, for example a
Ghostty tab or split, was closed) or SIGTERM, it MUST end its connection to the server cleanly, so that
the server sees the client leave at once instead of keeping it as a lost client (SRV-CLIENT-004). The
block keeps running.

### ATTACH-KEYS-001: Key routing
Verification: unit
Source: nemo-choice (attach plays the part of a Rex app client)
At start, and again after each `keymap_changed` event, attach asks for `client.keymap`. When the keymap
has bindings it routes typed input through the key bindings (KEY-MATCH-002, KEY-MATCH-003); when it has
none it uses the raw relay of ATTACH-RELAY-001, with no added delay. Modes that the new keymap still has
stay active across a reload; an unfinished sequence is dropped.

### ATTACH-KEYS-002: Decoding typed input
Verification: unit
attach splits what the terminal sends into key presses (control bytes, printable text and UTF-8, Alt as an
ESC prefix, the xterm cursor, editing and function key sequences with modifier parameters, and the kitty
keyboard protocol's `CSI … u` form with event types), bracketed pastes, and everything else (mouse and
focus reports, replies to queries, unknown sequences). Shifted symbols are read with a US layout
(`%` is `shift+5`). A lone ESC, or an unfinished sequence, waits 30 ms for the rest before it counts as
typed by itself.

### ATTACH-KEYS-003: Performing bindings
Verification: unit
Keys that no binding takes, pastes (whole, markers included), releases and every other report go to the
block as the bytes typed; a paste is never matched against bindings. For a bound key attach performs:
`client.key.forward` with a `client.key` request for that key, whose `prefix` holds the sequence's keys before it;
`pane.send_key {key}` by typing that key into the block; the mode actions itself; and any action the
server lists in `client.keymap`'s `actions` (the config's and block actions) through `client.action`
with the session and the attached block. Bindings to other app actions are skipped (KEY-MATCH-002), so the
binding below them, or the block, gets the key. Bytes typed before a performed key are sent before it is
performed. A performed action that fails uses up the key without ending attach.

### ATTACH-KEYS-004: Detaching with bindings
Verification: unit
Ctrl-] still detaches while bindings are routed, whatever the keymap binds to it, unless it is part of a
paste; keys before it in the same read are handled first.

### ATTACH-SIZE-001: Size ownership
Verification: unit
A RESIZE from a data connection is a resize asked for by the client that took the connection's ticket,
under the rules of TERM-RESIZE-005: it is kept as that client's desired size and applied when that client
owns the block or nobody does. Blocks a client creates while attached are its own (TREE-OWNER-001), and
blocks nobody owns follow the latest RESIZE. Phase 0 has no smallest-client rule; the Ghostty bridge gives
each block one attach.

## Changelog
- 2026-12-17: first draft.
- 2026-12-17: key routing through the config's bindings (ATTACH-KEYS-001..004), closing DEV-020.
- 2026-12-18: ATTACH-SIZE-001 follows block ownership (TERM-RESIZE-005).
