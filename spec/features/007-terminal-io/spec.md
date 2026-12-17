# 007: terminal blocks and I/O

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated.

### TERM-SPAWN-001: Process start
Verification: conformance
A terminal block runs `options.command` (argv, executed directly) or, when it is absent, the user's login
shell from `$SHELL`. The process starts in its own session with a controlling PTY, in `options.cwd` or the
user's home directory. The initial size is 80×24 until a client sets one.

### TERM-ENV-001: Environment
Verification: conformance
The child environment MUST include `TERM=xterm-256color`, `COLORTERM=truecolor`, `REX_BLOCK`,
`REX_SESSION`, `REX_SERVER` (the server's `unix://` endpoint) and the `NEMO_*` equivalents. It MUST also
include `OSC7577_TOKEN` (see OSC7577 TOKEN requirements). Variables that pointed at another
multiplexer's pane are removed: `REX_*` and `NEMO_*` from the server's own environment, `TMUX` and
`TMUX_PANE`.

### TERM-VT-001: Terminal state
Verification: unit
Every byte the process writes MUST be fed, in order, to the block's VT emulator (`internal/vt`), which
keeps the screen, the alternate screen and the scrollback (up to 64 MiB of text, at least 100,000
lines). Replies the emulator generates (DA, DSR, …) MUST be written back to the PTY.

### TERM-WRITE-001: block.method write
Verification: diff
`write {"data":TEXT}` sends TEXT to the program unchanged, as if typed, and returns `{}`.

### TERM-WRITE-002: A program that does not read
Verification: unit
Source: nemo-choice. Input to one block MUST NOT block anything else on the server. A write that the
program has not accepted within 5 s fails with `block_unavailable` ("the program is not reading its
input"); bytes already queued keep their order. A request that timed out before its write began is never
written later; one whose write had begun completes. Writes are done by one writer per block, never while a
server-wide lock is held. The interactive data stream has no timeout: it stops reading the client's frames
while an input write is pending (backpressure), so a slow program never ends an attach.

### TERM-KEY-001: client.key
Verification: diff
`client.key` with `key {key, mods, text, unshifted_codepoint, action}` encodes a press as the bytes a
terminal sends, using legacy encoding unless the program enabled the kitty keyboard protocol. Releases send
nothing in legacy mode. The response is `{"handled":false}` when no Lua function took the key first
(KEY-FN-001 in 012-config-lua).

### TERM-FORMAT-001: block.method format (capture)
Verification: diff
`format {"format":"text","trim":B,"unwrap":B,"max_bytes":N}` returns `{"content","total","eof"}`.
`content` is the scrollback followed by the screen, one line per row, with trailing spaces removed from
each line. With `trim`, trailing blank lines are removed. With `unwrap`, rows joined by soft wraps
(TERM-FORMAT-003) become one line. `total` is the byte length of the whole text; `eof` is false when `max_bytes` cut it short (the
CLI then requests the rest with `offset`).

### TERM-FORMAT-002: Bounded replies
Verification: unit
Source: nemo-choice. One `format` reply carries at most 128 KiB of content, whatever `max_bytes` says (or
when it is absent), so that the reply always fits in a control message even when every byte needs JSON
escaping; `eof` is then false and the caller pages with `offset`. A large scrollback can never break the
control connection. Every reply that is not at `eof` carries at least one whole character, even when `max_bytes` is smaller
than that character, so paging always moves forward.

### TERM-FORMAT-003: Soft wraps
Verification: conformance
The emulator records, for each row of the screen, the alternate screen and the scrollback, whether the row
is soft-wrapped. A row becomes soft-wrapped only when the cursor sat past its last column, pending a wrap,
and a printed character moved it on to the next row; a wide character that does not fit in the last column
also wraps, and that empty column is not part of the text. A row that merely holds a character in its last
column is not soft-wrapped, so a line exactly as wide as the screen followed by a newline stays its own line
under `unwrap`. The flag stays with the row when it moves: scrolling into the scrollback, scroll regions,
reverse index, inserted and deleted lines. It is cleared when the row is erased to its end or as a whole
(EL 0 and 2, ED, ECH, DCH and erasing a whole screen, including entering the alternate screen), and on the
row above the cursor when IL or DL runs there. Erasing to the left (EL 1), inserting characters (ICH) and
overwriting characters keep it (observed). Under `unwrap`, a soft-wrapped row contributes all its columns,
blank ones included, so spaces at the wrap point survive; trailing spaces are removed from the joined line.

### TERM-PROCESS-001: block.method process
Verification: diff
`process` returns `{"last_exit":null|{exit_code,…},"child":PROC,"foreground":PROC|null,"home":DIR}`, where
PROC is `{pid,user_id,user,name,path,invoked_path,argv0,cwd}` for the child and for the foreground process
group leader.

### TERM-PROCESS-002: Foreground changes
Verification: conformance
A new block announces `process_changed {generation: 1, foreground: null}`. Each later change of the
PTY's foreground process group emits `process_changed` with the next generation and the new foreground
process (the same object as `process.foreground`). Source: nemo-choice for how changes are found: nemo
polls the foreground group every 250 ms, so a process that lives less than that may go unreported.

### TERM-EXIT-001: Child exit
Verification: diff
When the process exits, the block emits `block_event child_exited {"exit_code":N,"error":"exit status N"}`
(`error` is omitted for 0; `exit_code` is -1 for a signal). With `options.exit.on_completion` false (as
`--keep-open` sends), the block stays open; otherwise the block closes after the event.

### TERM-CLOSE-001: Ending a block's program
Verification: unit
Closing a block (`block.close`, `session.close_window`, `session.destroy`, server stop) sends SIGHUP to
the program's process group at once and SIGKILL about 1 s later if it is still running (rex-observed: a
HUP-ignoring program was gone 1.04 s after `kill`). The closing request replies once the programs are
gone, waiting at most 3 s (nemo-choice for the cap). No process is left behind.

### TERM-TITLE-001: Window title
Verification: unit
Each OSC 0 or OSC 2 sequence the program writes emits the block event `title_changed` with `{"title"}` and,
when the foreground process is known, `"owner": {pid, name}`. Repeated and empty titles are reported too;
OSC 1 (icon name) and RIS are not (observed).

### TERM-NOTIFY-001: Desktop notifications
Verification: unit
OSC 9;TEXT emits the block event `desktop_notification {"title":"","body":TEXT}`, and OSC 777;notify;TITLE;BODY
emits it with that title (the body keeps any further `;`). OSC 777;notify with no body part, and OSC 99, emit
nothing (observed).

### TERM-PROGRESS-001: Progress reports
Verification: unit
OSC 9;4;STATE[;N] emits the block event `progress_report {"state"[, "progress"]}`. States 0–4 are `remove`,
`set`, `error`, `indeterminate` and `pause`. `progress` is N clamped to 0–100; `set` without N reports 0,
`error` and `pause` without N omit it, a non-numeric N is omitted, and `remove` and `indeterminate` never
carry it. Any other state, or none, makes the sequence an ordinary OSC 9 notification of the text after
`9;`. Progress is not translated into program status records, and continues after OSC 7501 reports
(observed). The reference may delay a progress report that closely follows another; nemo emits each at once.

### TERM-RATE-001: Program-driven events are coalesced
Source: nemo-choice
Verification: unit
`title_changed`, `desktop_notification` and `progress_report` are raised by whatever the program prints, so
each block sends at most one of each name per 50 ms: the first at once, and later ones within that time
collapse into the latest, sent when it ends. A program printing titles in a loop cannot fill the clients'
queues; rapid notifications keep only the last. Looking up the owner reads only the process name.

### TERM-RESIZE-001: Size
Verification: unit
The PTY size follows the size set by the block's owning client (`block.event` resize, or attach). A change
resizes the emulator first and then the PTY (TIOCSWINSZ), so the program's SIGWINCH sees a consistent
state. `block.method resize {columns, rows}` takes 1–65535 for each (else `bad_request`, "columns must be
between 1 and 65535", as observed); `block.method size` reports `{columns, rows, cell_width_px,
cell_height_px, owner, desired}`.

### TERM-RESIZE-002: Bounded emulator grid
Verification: unit
Source: nemo-choice. Any size from 1 to 65535 is accepted and given to the PTY, but the emulator's grid is
clamped to 1000 columns × 500 rows, so no size can exhaust the server's memory (DEV-007).

### TERM-RESIZE-003: Reflow
Verification: conformance
A change of width reflows the main screen and its scrollback (observed): rows joined by soft wraps are one
line, which is wrapped again at the new width, so `capture` and `capture --unwrap` show the text laid out
for the new size and no text is cut. The cursor stays on the same character. When reflowing adds rows, or
the height shrinks, blank rows below the cursor are dropped first and then rows from the top move into the
scrollback; when the height grows, rows come back from the scrollback. The alternate screen is not
reflowed: it is cut or padded and its soft wraps are dropped when the width changes.

### CLI-IO-001: block send, send-key and capture
Verification: conformance
`block send`, `block send-key` and `block capture` are the top-level `send`, `send-key` and `capture` under
another name: same flags, requests and output.

### CLI-IO-002: Window option
Verification: conformance
`send`, `send-key`, `capture` and `block call` (and their `block` forms), `block rename` and `block close`, take
`-w WINDOW`. The window is resolved in the session that `-s` (or the default) gives; the block is then the
`-b` block within that window, or the window's focused block. A window that is missing or ambiguous is a
target error (exit 3).

### CLI-IO-003: send-key --action
Verification: conformance
`send-key --action ACTION` sends only ACTION (`press`, `release` or `repeat`) for each key, instead of a
press followed by a release. Any other value is a usage error (exit 2), found before connecting.
