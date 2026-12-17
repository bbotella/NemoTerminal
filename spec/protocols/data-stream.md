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
calling connection MUST be attached to `session_id`, otherwise the call fails with `conflict`. A block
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
On success the server sends ACCEPT: `0x81`, a 16-byte channel ID, a little-endian u32 (60000 observed;
nemo sends the ticket lifetime in milliseconds), and the 8-byte channel nonce, little-endian. 29 bytes in
all. Data frames follow.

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
Source: rex-observed, nemo-choice for the refusal. In the reference, the first data frame of
`rex.data.terminal.v1` is a terminal snapshot serialised in libghostty-vt's own format (it starts with
the bytes `GHOSTSNP`). nemo cannot produce that format until it uses libghostty-vt (architecture,
phase 1), so nemo refuses `rex.data.terminal.v1`: `data.connect` naming it succeeds, and the data
connection is rejected with reason `0x07`. Listed as DEV-005.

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
reattaches and gets a fresh snapshot. A slow data client never slows the program or other clients.

## Open questions
- Q1: the meaning of ACCEPT's 16-byte field and the u32 (60000) are inferred, not confirmed.
- Q2: frames of `rex.data.terminal.v1` after the snapshot are not yet probed.

## Changelog
- 2026-12-17: first draft from spike S2.
