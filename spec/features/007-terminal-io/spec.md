# 007: terminal blocks and I/O

Status: draft. Source: rex-observed (Rex 1.0.1) unless stated.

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

### TERM-KEY-001: client.key
Verification: diff
`client.key` with `key {key, mods, text, unshifted_codepoint, action}` encodes a press as the bytes a
terminal sends, using legacy encoding unless the program enabled the kitty keyboard protocol. Releases send
nothing in legacy mode. The response is `{"handled":false}` when no Lua binding consumed the key (always,
until 012-config-lua).

### TERM-FORMAT-001: block.method format (capture)
Verification: diff
`format {"format":"text","trim":B,"unwrap":B,"max_bytes":N}` returns `{"content","total","eof"}`.
`content` is the scrollback followed by the screen, one line per row, with trailing spaces removed from
each line. With `trim`, trailing blank lines are removed. With `unwrap`, rows joined by soft wraps become
one line. `total` is the byte length of the whole text; `eof` is false when `max_bytes` cut it short (the
CLI then requests the rest with `offset`).

### TERM-PROCESS-001: block.method process
Verification: diff
`process` returns `{"last_exit":null|{exit_code,…},"child":PROC,"foreground":PROC|null,"home":DIR}`, where
PROC is `{pid,user_id,user,name,path,invoked_path,argv0,cwd}` for the child and for the foreground process
group leader.

### TERM-EXIT-001: Child exit
Verification: diff
When the process exits, the block emits `block_event child_exited {"exit_code":N,"error":"exit status N"}`
(`error` is omitted for 0; `exit_code` is -1 for a signal). With `options.exit.on_completion` false (as
`--keep-open` sends), the block stays open; otherwise the block closes after the event.

### TERM-RESIZE-001: Size
Verification: unit
The PTY size follows the size set by the block's owning client (`block.event` resize, or attach). A change
resizes the emulator first and then the PTY (TIOCSWINSZ), so the program's SIGWINCH sees a consistent
state.
