# Data stream (`/api/data`)

Status: draft. Implemented by `internal/server` (server side) and `pkg/clientcore` (client side).
Source: rex-observed (black-box probe of Rex 1.0.1, spike S2) unless stated.

A data connection streams one block's content to one client. It is opened with a one-time ticket from
the control connection, then carries binary frames in a block-specific subprotocol.

## Tickets

### DATA-TICKET-001: data.connect
Verification: conformance
`data.connect {session_id, block_id, data_ref_id, subprotocol?}` returns `{ticket, expires_in_ms}`. The
ticket is 16 random bytes, sent as 22 characters of unpadded base64url; `expires_in_ms` is 60000. The
caller's connection MUST have attached `session_id` first; if it has not, the call fails with `conflict`. A block
that is not in the session gives `not_found`; a malformed `data_ref_id` or `subprotocol` gives
`bad_request`. Terminal blocks offer one data source, `terminal`.

### DATA-TICKET-002: Single use
Verification: unit
A ticket is valid once, for the principal that obtained it, until it expires. Presenting it uses it up
even when the handshake then fails. When `subprotocol` was given, the ticket only works on a data
connection that negotiated that subprotocol.

## Handshake

### DATA-HS-001: Opening
Verification: conformance
The client opens a WebSocket to `/api/data`, offering one subprotocol. Every message on a data
connection is binary. The client's first message is HELLO: the byte `0x01` followed by the 16 ticket
bytes (decoded from base64url). Bytes after the ticket are ignored.

### DATA-HS-002: Accept
Verification: conformance
On success the server sends ACCEPT, 32 bytes in all:

| Offset | Size | Contents |
|---|---|---|
| 0 | 1 | `0x81` |
| 1 | 16 | channel ID: random, different on every data connection, unrelated to the ticket |
| 17 | 3 | zero |
| 20 | 4 | little-endian u32, always 60000 in the reference; nemo sends the ticket lifetime in milliseconds, which is the same value |
| 24 | 8 | little-endian u64 channel nonce, random per connection |

In `rex.data.terminal.v1` the nonce is the number that marks the stream's in-band control messages
(DATA-TERM-001), so a program cannot forge one without knowing it. nemo's own subprotocol does not use it
in-band; it is random and never zero. Data frames follow.

### DATA-HS-003: Reject
Verification: conformance
On failure the server sends REJECT, `0x82` plus one reason byte, then closes the WebSocket:

| Reason | Meaning | Close code |
|---|---|---|
| `0x01` | Unknown, expired, used or foreign ticket | 1008 |
| `0x05` | Malformed HELLO | 1002 |
| `0x07` | Subprotocol does not match the ticket's | 1008 |

The close reason text is `data handshake rejected`.

## Terminal subprotocols

### DATA-TERM-001: rex.data.terminal.v1
Verification: conformance
Source: rex-observed, nemo-choice for the refusal. In the reference, the frames of
`rex.data.terminal.v1` after ACCEPT are (informative; observed on Rex 1.0.1):
- The first is a terminal snapshot serialised in libghostty-vt's own format (it starts with the bytes
  `GHOSTSNP`).
- After it, each binary message is a run of the program's output bytes exactly as written, with no type
  byte or header: echoed input, CR LF, escape sequences such as OSC 0 and OSC 7501, and BEL all arrive
  verbatim. A message holds whatever one read returned.
- Server events that concern the stream are carried in-band in the same byte stream, as an APC string
  `ESC _ rex1 ; NONCE ; JSON ESC \`, where NONCE is the ACCEPT nonce in decimal and JSON is an object with
  a `type`. Seen: `{"type":"resize","cols":…,"rows":…,"cell_width_px":…,…}` after a block resize, and
  `{"type":"child_exited","exit_code":N}` when the program exits. The connection stays open after the
  exit; a connection opened after the exit gets the snapshot followed by the same `child_exited` message.
  Bell, title and program-status sequences are not turned into such messages.
- No client-to-server message was found to do anything: raw bytes, and bytes prefixed with `0x02`,
  `0x03`, `0x04`, `0x10`, `0x11` or `0x20`, neither reached the program nor closed the connection.
- An idle connection stayed open for 150 s without any server message, so the u32 60000 of ACCEPT is not
  an idle timeout of the server's (its meaning is still not known).

nemo cannot produce the snapshot format until it uses libghostty-vt (architecture, phase 1), so nemo
refuses `rex.data.terminal.v1`: `data.connect` naming it succeeds, and the data connection is rejected
with reason `0x07`. Listed as DEV-005.

### DATA-TERM-002: nemo.data.terminal.v1
Verification: unit
Source: nemo-choice. Frames after ACCEPT, each one WebSocket message:

| Byte 0 | Direction | Body |
|---|---|---|
| `0x10` SNAPSHOT | server→client | u16le cols, u16le rows, then ANSI bytes that repaint the screen from a reset terminal: scrollback is not included; cursor position and the alternate screen are |
| `0x11` OUTPUT | server→client | bytes the program wrote, in order, with nothing dropped after the snapshot |
| `0x12` EXIT | server→client | i32le exit code; the stream ends after it |
| `0x20` INPUT | client→server | bytes to write to the program, as `block.method write` |
| `0x21` RESIZE | client→server | u16le cols, u16le rows; the block takes this size (TERM-RESIZE-001) |

The snapshot and the first OUTPUT frame are taken atomically: no byte is both in the snapshot and
repeated in OUTPUT, and none is lost between them.

### DATA-TERM-003: Back-pressure
Verification: unit
Source: nemo-choice. A data connection whose unsent OUTPUT exceeds 8 MiB is closed with 1008; the client
reattaches and gets a fresh snapshot. A slow data client never slows the program or other clients. The
limit counts bytes, however many reads they came in (some kernels hand output over a few dozen bytes at a
time), and the output queued for a connection is sent together, in OUTPUT frames of at most 256 KiB. While output
streams, a connection gets at most one batch every 2 ms; output after a quiet spell (2 ms or more since the
last batch), such as the echo of a key, is sent at once.

## Open questions
- Q1 (settled, except the u32's purpose): ACCEPT is 32 bytes, not 29 as first recorded. Comparing ten
  connections showed a 16-byte field that is random per connection and unrelated to the ticket, then three
  zero bytes, then the u32 60000 (unchanged when the ticket was used 5 s after it was issued, and not
  enforced as an idle timeout in 150 s), then an 8-byte nonce that reappears in decimal in the in-band
  control messages (DATA-TERM-001). nemo now sends the same layout (DATA-HS-002). What the u32 is for
  could not be observed.
- Q2 (settled): frames after the snapshot are raw output plus in-band APC control messages
  (DATA-TERM-001). The client-to-server message format could not be found by probing.

## Changelog
- 2026-12-17: first draft from spike S2.
- 2026-12-17: ACCEPT corrected to 32 bytes; `rex.data.terminal.v1` frames after the snapshot documented.
