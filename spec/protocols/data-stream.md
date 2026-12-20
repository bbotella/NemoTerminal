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
| `0x02` | `rex.data.terminal.v1` only: the ticket's client is already connected to this block | 1008 |
| `0x05` | Malformed HELLO | 1002 |
| `0x07` | Subprotocol does not match the ticket's, or the server does not serve it for this block (DATA-TERM-001) | 1008 |

The close reason text is `data handshake rejected`. For `0x02`, "client" is the control connection that
called `data.connect`: two clients of the same user each get their own connection, and a client may connect
again once its earlier connection has closed (observed on Rex 1.0.1, even after the program had exited).

## Terminal subprotocols

### DATA-TERM-001: rex.data.terminal.v1
Verification: conformance
Source: rex-observed (Rex 1.0.1), nemo-choice for the blocks that refuse it. After ACCEPT, the stream is:
- First, one binary message holding a terminal snapshot in libghostty-vt's own format: the bytes
  `GHOSTSNP`, then a little-endian u16 format version (1 on Rex 1.0.1 and in nemo). It holds the whole
  terminal: screen, scrollback, title, modes, palette and the parser's state. When the program's output
  stopped inside a sequence (an OSC, a CSI, half a UTF-8 character), the snapshot carries the unfinished
  part, so the client's parser goes on from where the server's is.
- After it, the program's output bytes exactly as written, with no type byte or header, and the stream's
  in-band events (DATA-TERM-004..006). A message holds output or one event, never both; where output is
  cut into messages is not significant.

nemo serves this subprotocol for blocks whose terminal engine writes that snapshot, which is the
libghostty-vt engine (`terminal.engine`, CFG-SET-005; builds with the `ghostty` tag). It writes the same
format version as the reference, with the same library. A block of the cvt engine, and every block of a
build without the tag, refuses it as before: `data.connect` naming it succeeds, and the data connection
is rejected with reason `0x07` (DEV-005 covers that case). `nemo.data.terminal.v1` is unchanged either
way.

### DATA-TERM-004: What follows the snapshot
Verification: conformance
Source: rex-observed.
- Output: each byte the program writes, in order, nothing dropped or repeated after the snapshot.
- Client to server: nothing. The client's messages, binary or text, are read and ignored; they reach
  neither the program nor the stream, and do not close the connection (seen on Rex whether or not the
  client owned the block). A client types with `block.method write` and sets the size with
  `block.method resize` on its control connection.
- Resize: each `block.method resize` sends the event
  `{"type":"resize","cols":C,"rows":R,"cell_width_px":W,"cell_height_px":H,"owner":O}` to every
  connection of the block, a repeated size too. `cols` and `rows` are the size asked for. `W` and `H` are
  the cell size in pixels last given to `resize` (TERM-RESIZE-001), 8 and 16 until one is. `O` is the
  block's owning client ID, or `null` when it has none. The event comes before any output written after
  the resize, such as the program's redraw after SIGWINCH.
- An in-band event is the APC string `ESC _ rex1 ; NONCE ; JSON ESC \`, where NONCE is the ACCEPT nonce
  in decimal (DATA-HS-002), so a program cannot forge one without knowing the nonce, and JSON is an object
  with a `type`. Bell, title, pwd and program status sequences stay in the output as the program wrote
  them; they are not turned into events.

### DATA-TERM-005: Where events go in the stream
Verification: conformance
Source: rex-observed; the deadline is measured, about 250 ms on Rex 1.0.1. An event is only put between
sequences, so the client's parser cannot take it as part of the program's own sequence. When the output
is inside a sequence at the time of the event (after a lone ESC, inside a CSI, an OSC or another control
string, or between the bytes of a UTF-8 character), the event waits and goes out right after the byte
that ends the sequence, even when more output follows in the same read (`tle BEL four` gives `tle BEL`,
the event, then `four`). If the output is still inside a sequence 250 ms after the event, the server
closes the connection with 1013 and the reason `data reconnect required`; the client opens a new one and
gets a fresh snapshot, which carries the unfinished sequence. nemo finds the boundaries with a small
tracker of its own over the output (ESC, CSI, OSC ended by BEL or ST, DCS, SOS, PM and APC ended by ST,
CAN and SUB ending any of them, UTF-8 lengths), so it can differ from the engine's parser in rare corners.

### DATA-TERM-006: Program exit
Verification: conformance
Source: rex-observed. When the program has exited and its last output has been sent, each connection gets
`{"type":"child_exited","exit_code":N}`, where N is the exit status, or -1 when a signal ended the program.
When the output stopped inside a sequence, a message holding only CAN (`0x18`) comes first, so the
client's parser is back between sequences; nemo feeds the same CAN to its own terminal, so later
snapshots agree. The connection stays open after the exit: resize events still arrive, and it ends as
DATA-TERM-007 says. A connection opened after the exit gets the snapshot, then `child_exited`.

### DATA-TERM-007: How a connection ends
Verification: conformance
Source: rex-observed, except where marked. The server closes a `rex.data.terminal.v1` connection:

| When | Close code | Reason |
|---|---|---|
| The block closes (`block.close`, `session.destroy`) | 4000 | `block closed` |
| The ticket's client goes away (its control connection closes, or it detaches from the session) | 1001 | `data provider canceled` |
| The server stops | 1001 | `data provider canceled` |
| An event could not be placed in time (DATA-TERM-005) | 1013 | `data reconnect required` |
| No snapshot can be taken, after ACCEPT (Rex: an unfinished sequence between 60,000 and 70,000 bytes long; nemo keeps 64 KiB of one) | 1011 | `data provider failed` |
| nemo-choice: the client is too slow (DATA-TERM-003) | 1013 | `data reconnect required` |

A client closing its connection ends only that connection; the block and its program go on. nemo-choice:
when the block closes, each connection first gets what was already queued for it, so the program's last
output and `child_exited` come before the 4000 close; an event still waiting for the output to leave a
sequence is dropped.

### DATA-TERM-002: nemo.data.terminal.v1
Verification: unit
Source: nemo-choice. Frames after ACCEPT, each one WebSocket message:

| Byte 0 | Direction | Body |
|---|---|---|
| `0x10` SNAPSHOT | server→client | u16le cols, u16le rows, then ANSI bytes that repaint the screen from a reset terminal: scrollback is not included; cursor position, the alternate screen, the title (OSC 2, without control characters) and the modes that decide how input is sent (cursor and keypad keys, mouse reports and their encoding, focus reports, bracketed paste) are |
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
time), and the output queued for a connection is sent together, in OUTPUT frames of at most 256 KiB. A batch of
4 KiB or more holds the next one back for 2 ms, so heavy output goes in few large batches; smaller batches,
such as the echo of a key, are sent at once until 2 ms have seen 16 of them or 4 KiB in all, after which
the rest of those 2 ms is waited out. The same limits hold for `rex.data.terminal.v1`,
whose messages carry the bytes without a frame type; a connection over the limit is closed with 1013,
`data reconnect required`, the code that tells a client of that subprotocol to reconnect (DATA-TERM-007).

## Open questions
- Q1 (settled, except the u32's purpose): ACCEPT is 32 bytes, not 29 as first recorded. Comparing ten
  connections showed a 16-byte field that is random per connection and unrelated to the ticket, then three
  zero bytes, then the u32 60000 (unchanged when the ticket was used 5 s after it was issued, and not
  enforced as an idle timeout in 150 s), then an 8-byte nonce that reappears in decimal in the in-band
  control messages (DATA-TERM-001). nemo now sends the same layout (DATA-HS-002). What the u32 is for
  could not be observed.
- Q2 (settled): frames after the snapshot are raw output plus in-band APC control messages
  (DATA-TERM-004). The client sends nothing that the server acts on: input and size go through the
  control connection (DATA-TERM-004).
- Q3: no Rex client of this subprotocol can be driven in a test. Rex 1.0.1's CLI has no attach command
  (`block stream` is a stub, CLI-STUB-001); only the Rex app opens these streams. nemo's side was checked
  against the reference's traffic (spec/behavior/data-rex-terminal.txtar, recorded on Rex 1.0.1) and by
  decoding snapshots of both servers with libghostty-vt's decoder, not by attaching the Rex app.

## Changelog
- 2026-12-17: first draft from spike S2.
- 2026-12-17: ACCEPT corrected to 32 bytes; `rex.data.terminal.v1` frames after the snapshot documented.
- 2026-12-18: `rex.data.terminal.v1` served for libghostty-vt blocks; REJECT `0x02`, resize events,
  event placement, exit and close codes observed and specified (DATA-TERM-004..007).
