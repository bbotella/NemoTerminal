# 007: terminal blocks and I/O

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated.

### TERM-SPAWN-001: Process start
Verification: conformance
A terminal block runs `options.command` (argv) through the user's shell (TERM-SHELL-001) or, when it is
absent, that shell itself as a login shell (`argv[0]` starting with `-`). The shell is `$SHELL`, or
`/bin/sh` when that is unset. The process starts in its own session with a controlling PTY, in
`options.cwd`, or in the user's home directory when that is empty or is not a directory (observed: a
missing directory is not an error). A relative `options.cwd` is taken from the server's own working directory (observed; a server the CLI
starts on demand runs in the home directory, `nemo-choice`), and the CLI
sends `--cwd` as given, expanding only a leading `~/`. `PWD` names the directory it starts in, as given
(relative too, and without resolving links), whatever `env` holds (observed). Paths are joined without
being cleaned, so a `..` after a symbolic link goes up from where the link leads; a program named with a
relative path containing a `/` must exist at the cleaned path as well, else the start fails, while an absolute
path is only checked as given. A relative name is then run as given from the directory, so a script sees
it unchanged in `$0` (observed). The program
and the shell are found as the started process would find them: a name with a `/` from that directory, any other name in the absolute directories of the child's own `PATH` (with the client's
`env` applied; relative entries are not searched, observed), not the server's. The initial size is 80×24
until a client sets one. The
nemo-only option `ephemeral` does not change how the process starts (TREE-DETACHED-003).

### TERM-SHELL-001: Shell options
Verification: unit
A terminal block's options also take `shell` (a path or a name looked up in `PATH`; empty means `$SHELL`),
`login` (default true) and `interactive` (default false); the CLI sends them for `--shell` and
`--interactive` (CLI-SHELL-001). With a `command`:
- by default the command runs through the shell, which reads its login startup files (`-l` when `login`
  holds) and, with `interactive`, its interactive ones too (`-i`), then replaces itself with the command
  (`exec`), so the command keeps the shell's process and sees the environment those files set. A command
  that cannot be found is then reported by the shell in the terminal; the block is still created. This
  applies only to shells whose syntax is known, judged by the shell's file name or, for a symbolic link,
  the name of the file it points to: `sh`, `bash`, `zsh`, `dash`, `ash`, `ksh`, `mksh`, `oksh`, `pdksh` and
  `yash` run `exec` with individually quoted literal arguments so that `set --` in a startup script cannot replace the command. `fish` runs
  `exec $argv` with the command as `$argv` (nemo-choice; written from fish's documented handling of
  arguments after `-c`, not yet run against a real fish);
- native Nushell uses a literal list of strings with `exec` and reads its login configuration when requested (TERM-NU-001).
- any other shell, such as `csh`, `tcsh` or elvish, is not handed the command, since nemo cannot
  pass it argv safely in that shell's syntax: the command starts directly, as with `none` below, without
  reading startup files, and `interactive` is accepted but has no effect. Observed: the reference does the
  same for `csh` and `tcsh` (argv[0] is the resolved path, no startup file's variables are set, `--interactive`
  is accepted, and a missing command fails the request). nemo-choice: falling back to `/bin/sh -l` was
  rejected, because a csh user's environment is not in the POSIX profile and reading it would differ from
  the reference;
- `shell: "none"` starts the command directly, with the resolved path as `argv[0]` (or `-NAME` when
  `login` is given as true); a command that cannot be found fails the request with `bad_request`
  (`creating "FLAVOR": executable "NAME" not found in PATH "…"`);
- an explicit missing or non-executable shell path fails before process creation. A shell name
  not found in `PATH` fails the request as above.
Without a `command`, `shell` names the shell to start (`none` is then just a name), and `login: false`
starts it without the leading `-`. `interactive` without a command, or with `shell: "none"`, fails with
`bad_request` (nemo's message). (The reference starts programs through macOS `login(1)`; nemo starts them
itself, so how the shell is reached differs, not what it reads. Observed besides: the reference takes the
default shell from the account database rather than `$SHELL`, and tells shells apart by running a probe
command in them; nemo uses `$SHELL` and the shell's name.)

### TERM-ENV-001: Environment
Verification: conformance
The child environment MUST include `TERM`, `COLORTERM=truecolor`, `REX_BLOCK`, `REX_SESSION`, `REX_SERVER`
(the server's `unix://` endpoint) and the `NEMO_*` equivalents. `TERM` is the terminal type the server
chose when it started (TI-PICK-001, TI-PICK-002 in 018-terminfo): `xterm-256color` unless the account is
set up for `xterm-rex` or `NEMO_TERM`/`REX_TERM` names another type; a client's `env` option cannot replace
it. It MUST also include `OSC7577_TOKEN` (see OSC7577 TOKEN requirements). Variables that pointed at
another multiplexer's pane are removed, and `PWD` is replaced (TERM-SPAWN-001): `REX_*` and `NEMO_*` from the server's own environment, except
`REX_TERM` and `NEMO_TERM` (TI-PICK-003), `TMUX` and `TMUX_PANE`. `SSH_AUTH_SOCK` is the terminal's own
agent link (FWD-AGENT-001 in 020-files).

### TERM-ENV-002: The outer terminal's variables
Verification: unit
Source: rex-observed (the families below are those the reference leaves out of a pane; the exact list
is nemo's)
A pane's program talks to the server's emulator, not to the terminal the server was started from, so
variables describing that outer terminal are left out of the child environment: `TERM`, `COLORTERM`,
`COLORFGBG`, `TERMINFO`, `STY`, `WINDOW`, `WINDOWID`, `SCREENDIR`, `CONEMUANSI`, and every variable
whose name starts with `TERM_`, `TERMINAL_`, `LC_TERMINAL`, `GHOSTTY_`, `KITTY_`, `WEZTERM_`,
`ITERM`, `KONSOLE_`, `ALACRITTY_`, `WT_`, `VTE_`, `VSCODE_`, `WARP_`, `HYPER_`, `TABBY_`, `CONEMU`,
`TMUX`, `ZELLIJ` or `STY_`. Other variables (`EDITOR`, `PATH`, `WINDOW_X`, …) are passed on. `TERMINFO_DIRS` is passed on too, though
the reference drops it (DEV-046): it is the account's search path, and the pane's `TERM` is chosen with it
(TI-FIND-001), so a pane must find the entry where the choice found it.

### TERM-ENV-003: TERM_PROGRAM
Verification: unit
Source: nemo-choice (the reference sets `rex` and its own version; DEV-046)
The child environment includes `TERM_PROGRAM=nemo` and `TERM_PROGRAM_VERSION` set to the server's
version. The `terminal.program` and `terminal.program_version` settings (CFG-SET-003) change them: a
`terminal.program` string replaces the name and, unless `terminal.program_version` is also set, leaves
`TERM_PROGRAM_VERSION` out; `terminal.program = false` leaves out both; `terminal.program_version`
alone replaces the version and keeps the name. The values in force are those of the configuration the
server last read successfully, when the pane starts (a reload does not change running panes). A
client's `env` option cannot set either variable, also when the setting leaves them out.

### TERM-VT-001: Terminal state
Verification: unit
Every byte the process writes MUST be fed, in order, to the block's VT emulator (`internal/vt`; the engine is
chosen by CFG-SET-005), which keeps the screen, the alternate screen and the scrollback. Replies the emulator
generates (DA, DSR, …) MUST be written back to the PTY.

The server reads the PTY as soon as output arrives, so output is never held back before it is handled. After
a read of under 512 bytes it waits 20 µs before reading again, so the lines of a program that writes one at a
time are read together rather than one per read (nemo-choice). When three reads running after such a wait
come back with 1,000 bytes or more, the writer is filling the PTY during the wait; the wait is then 5 µs for
the next 10 ms.

The scrollback has two bounds, which every engine MUST keep: a line limit (100,000 rows) and a memory budget
of 64 MiB (67108864 bytes). Rows leave it only from the oldest end, and a soft-wrapped line is bounded the same
way, row by row, however long it is. How many rows the budget holds, and how closely the line limit is kept,
depend on the engine:
- cvt keeps exactly the newest 100,000 rows, and drops older rows sooner only when the rows it keeps would
  take more than 64 MiB, counting their text, cell widths, style runs and a fixed header per row, and each
  style and hyperlink (with its URL and parameters) once while any kept row uses it (nemo-choice). Rows are
  stored compactly: a row of plain text takes about its length in bytes plus a header, and styles are stored
  once per run of cells that share them. Rows that average under about 600 bytes, as rows of up to a few
  hundred columns do, all fit, so cvt guarantees at least 100,000 rows: that floor is cvt's alone.
- libghostty-vt keeps the scrollback in pages of rows and drops its oldest page whole when either bound is
  passed. A page holds from a few hundred rows (at 80 columns, about 590) to over a thousand at narrow
  widths, and the line limit is never less than one page; so the scrollback holds at most the line limit or
  one page, whichever is more, and just after a page goes it can hold up to a page fewer. Pages store every
  cell of a row, so the budget binds sooner than in cvt: about 96,000 rows at 80 columns and 38,000 at 200.
  The reference keeps its scrollback the same way (spec/architecture/libghostty-vt.md, gap 1).

### TERM-WRITE-001: block.method write
Verification: diff
`write {"data":TEXT}` sends TEXT to the program unchanged, as if typed, and returns
`{"bytes_written":N}`, N being the number of bytes of TEXT written (observed: `"echo hi"` gives 7).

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
terminal sends, from the modes the pane's program set: application cursor keys (`ESC [ ? 1 h` turns
unmodified arrows into `ESC O A` and so on), modifyOtherKeys, and the kitty keyboard protocol flags it
pushed, with which releases and repeats are reported too when it asked for event types. Without them,
releases send nothing and the legacy encoding applies: modifiers on cursor and function keys are a
parameter (super counts), Enter, Tab and Escape with modifiers that have no plain form are
`CSI 27 ; mods ; code ~` (Shift+Enter is `ESC [ 27 ; 2 ; 13 ~`), F13 to F20 have codes of their own, and
a key without `text` sends a control code only for Ctrl (never with Shift), or ESC and the key for Alt.
An Alt that `consumed_mods` names for a key with `text` (Option composing a character) is not a modifier
of the key in any encoding: the text is sent as typed, or in the kitty protocol as a key without
modifiers (observed).
`block.event` key events are encoded the same way. The libghostty-vt engine uses that library's encoder;
the cvt engine has the legacy encoding only, checked against it key by key. The response is
`{"handled":false}` when no Lua function took the key first (KEY-FN-001 in 012-config-lua).

### TERM-EVENT-001: block.event
Verification: conformance
Source: rex-observed (Rex 1.0.1). `block.event {session_id, block_id, event: {type, payload}}` hands a client's
input event to a terminal block, which turns it into what a terminal sends its program, written to the PTY;
Lua key bindings are not consulted. The reply is `{}`. `type` is `focus`, `paste`, `key`, `mouse` or `wheel`;
any other is `bad_request`, `event type "T" is not supported by this server`. A missing payload reads as
empty; a payload whose fields have the wrong JSON types is `bad_request` ("decoding T event payload: …"). An
unknown block is `not_found`. Ownership (TREE-OWNER-005) governs a block's size, not its input: any client
may send events to a block, whoever owns it.

### TERM-EVENT-002: Focus events
Verification: conformance
Source: rex-observed (Rex 1.0.1). The payload is `{action}`, `in` or `out`; a missing action does nothing,
and any other is `bad_request`, `decoding focus event payload: unknown focus action "A"`. A block starts
focused and remembers the last action. Only a change is reported, and only to a program that turned focus
reporting on (mode 1004): `ESC [ I` for in, `ESC [ O` for out.

### TERM-EVENT-003: Paste events
Verification: conformance, unit
Source: rex-observed (Rex 1.0.1). The payload is `{text}`; an empty text sends nothing. These control
characters are sent as spaces: NUL, 0x03, 0x04, 0x05, 0x08, 0x0F, 0x11, 0x12, 0x13, 0x15, 0x16, 0x17, 0x1A,
ESC (0x1B), 0x1C and DEL (0x7F); the others, and C1 characters, are kept. As ESC is among them, pasted text
cannot end a bracketed paste early. When the program turned bracketed paste on (mode 2004) the text then goes
between `ESC [ 200 ~` and `ESC [ 201 ~`; otherwise each LF is sent as CR, so a CR LF line ending arrives
as two CRs (observed).

### TERM-EVENT-004: Key and mouse events
Verification: conformance, unit
Source: rex-observed (Rex 1.0.1). A `key` payload is the key object of `client.key` (TERM-KEY-001), with
`mods` a string, encoded the same way. A `mouse` payload is `{action, button, x, y, mods, buttons}`:
`action` is `press`, `release` or `motion` (missing: nothing is sent; any other: `bad_request`, `decoding
mouse event payload: unknown mouse action "A"`), `button` is `left`, `middle` or `right` (any other: nothing
is sent), `x` and `y` are the cell counted from 0, and `buttons` names the buttons held during motion.
Reports follow the program's mouse modes as xterm defines them: nothing without mouse tracking; X10 (9)
reports presses only, without modifiers; 1000 adds releases; 1002 adds motion while a button is held; 1003
adds all motion. A report's button code is 0, 1 or 2 (3 for a release in the older formats and for motion
with no button held), plus 4 for shift, 8 for alt and 16 for ctrl, plus 32 for motion. The format is SGR
(`ESC [ < code ; x+1 ; y+1 M`, `m` for a release) under mode 1006 or 1016, urxvt (`ESC [ code+32 ; x+1 ; y+1
M`) under 1015, UTF-8 (`ESC [ M` then code+32, x+33 and y+33 as characters) under 1005, and otherwise
`ESC [ M` then those three values as bytes, a cell beyond what a byte holds sending nothing. Under 1016 the
SGR report gives the centre of the cell in pixels, `x * W + W/2` and `y * H + H/2` (no 1 added), for the
cell size of the last `resize` (TERM-RESIZE-001), 8×16 until one is given. A motion report in the cell of
the block's last report (a press, a release, a motion or a wheel report, whatever its buttons or
modifiers) is not sent, except under 1016.

### TERM-EVENT-005: Wheel events
Verification: conformance, unit
Source: rex-observed (Rex 1.0.1). The payload is `{delta_x, delta_y, x, y, mods}`. One report is sent
however far the wheel moved: for the vertical axis when `delta_y` is not 0, else for the horizontal one.
The button is 64 for `delta_y` below 0, 65 above 0, 66 for `delta_x` below 0 and 67 above
0, plus the modifier bits, at the cell `x`, `y`, in the format of TERM-EVENT-004. Without mouse
tracking, or under X10, nothing is sent.

### TERM-FORMAT-001: block.method format (capture)
Verification: diff
`format {"format","trim","unwrap","max_bytes", extra_*}` renders the scrollback followed by the screen (only the
alternate screen while it is active). `format` is `text` (the default, also when empty), `html` or `vt`; a format
not in that list is a `bad_request` (`unknown format "X", want "text", "html", or "vt"`), and a negative `max_bytes`
with `bad_request` (`max_bytes N is negative`). In `text`, each row becomes one line: written cells
(TERM-FORMAT-004) as they are and blank cells before the row's last written cell as spaces; rows are joined
with `\n`. Rows without any written cell at the end of the output are always left out, the cursor's row
included. `trim` removes the spaces that end each line, written ones included, after that; it does not remove
lines, so a row of spaces becomes an empty line. Without `trim`, spaces a program wrote at the end of a line are
kept (a prompt `$ ` stays `$ `). `trim` has no effect on `html` and `vt`; `unwrap` (TERM-FORMAT-003) applies to
all three.

### TERM-FORMAT-002: Paged replies
Verification: unit
Sizes are counted as the text would take inside a JSON string, the way the reference counts them: `"`, `\`,
`\n`, `\r`, `\t`, `\b` and `\f` take 2 bytes; other control characters, `<`, `>`, `&`, U+2028 and U+2029
take 6; other characters take their UTF-8 length, and a byte that is not part of a valid character takes 1.
Without `max_bytes` (or with 0) the reply is `{"content"}` with the whole output; a reply that would not fit in
one control message (1 MiB) fails with `too_large` (`control response exceeds 1048576 bytes`), as every reply
does. With `max_bytes` N (values above 983040 are lowered to it), a reply whose content fits in N is
`{"content","total","eof":true}` (`total`, the byte length, left out when 0). Otherwise the reply is
`{"content","id","total"}` without `eof`: `content` is the longest start of the output that fits, never ending
inside a character and never empty, so paging always moves forward; the whole output is stored as result `id`
(TERM-BLOB-001), and the caller reads the rest from offset `len(content)`. There is no `offset` argument.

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
blank ones included, so spaces at the wrap point survive; the last row of the joined line ends as any row does.

### TERM-FORMAT-004: Written cells
Verification: unit
The emulator tells a cell a program printed a character in, a space included, from a blank cell: one never
written, or erased since (EL, ED, ECH, DCH, IL, DL and scrolling bring blank cells), whatever background the erase
left. Cursor movement and tabs leave cells blank. Written spaces stay written when the row moves to the
scrollback and when it is reflowed.

### TERM-FORMAT-005: The html format
Verification: unit
`html` wraps the lines of TERM-FORMAT-001 (`trim` ignored, trailing rows without text left out) in
`<div style="font-family: monospace; white-space: pre;">` … `</div>`, lines separated by `\n`. Each run of cells
with a style other than the default is wrapped in `<div style="display: inline;STYLE">` … `</div>`, where STYLE
lists, in this order and each ended by `;`: `color`, `background-color`, `text-decoration-color`,
`text-decoration-line` (`underline`, `line-through`, `blink`, space-separated), `text-decoration-style` (only
with an underline: `solid`, `double`, `wavy`, `dotted`, `dashed`), `font-weight: bold`, `font-style: italic`,
`opacity: 0.5` (faint), `visibility: hidden` (invisible) and `filter: invert(100%)` (inverse). A palette color
is `var(--vt-palette-N)`, any other `rgb(R, G, B)`. In text, `&`, `<`, `>`, `"` and `'` become `&amp;`, `&lt;`,
`&gt;`, `&quot;` and `&#39;`, and every non-ASCII character a decimal reference `&#N;`; blank cells are spaces.
Source: observed; overline is not rendered by nemo (its emulator does not keep it).

### TERM-FORMAT-006: The vt format
Verification: unit
`vt` renders every row (no row is left out), joined with `\r\n`, so that writing the result to a fresh terminal
redraws it; with `trim` the blank rows at the end are left out, while the spaces a program wrote stay (observed). Written cells are written as they are. A run of blank cells before the row's last written or styled
cell becomes `CSI N C`; when the cells carry a style (a background from an erase), it is set first and the run is
`CSI N X CSI N C`. Each change of style writes `CSI 0 m` followed by one sequence per attribute, in the order bold
(1), faint (2), italic (3), blink (5), rapid blink (6), inverse (7), invisible (8), strikethrough (9), underline
(`4`, or `4:N` for the other underline styles), foreground (`38;5;N` for a palette color, `38;2;R;G;B` otherwise),
background (48) and underline color (58); a change back to the default style is `CSI 0 m` alone, and a row that
ends styled ends with `CSI 0 m`. Hyperlinks are written as OSC 8 when they change and closed at the end of the
row. Source: observed.

### TERM-FORMAT-007: vt extras
Verification: unit
In the `vt` format, `extra_*` flags add terminal state. Before the rows: `extra_palette` (`OSC 4;N;rgb:RR/GG/BB ST`
for all 256 entries), `extra_modes` (`CSI N h`/`l` for each ANSI mode, then `CSI ? N h`/`l` for each DEC mode,
that differs from its default, by number) and `extra_tabstops` (`CSI 3 g`, then `CSI N G ESC H` for each stop past
the first column, then `CSI H`). After the rows: `extra_scrolling_region` (`CSI T;B r`, only when it is not the
whole screen), `extra_pwd` (`OSC 7;PWD ST` when a directory was reported), `extra_cursor` (`CSI Y;X H`),
`extra_style` (the cursor's style as in TERM-FORMAT-006), `extra_hyperlink` (the OSC 8 in effect, if any) and
`extra_charsets` (`ESC ( X`, `ESC ) X`, `ESC * X`, `ESC + X` for each of G0 to G3 that the program designated
since the last reset, ASCII included; then SO, `ESC n` or `ESC o` when G1, G2 or G3 is invoked into GL, and
`ESC ~` or `ESC |` when G1 or G3 is invoked into GR). Source: observed (`vt-extras`); the reference also writes
a NUL before the ST of `extra_pwd`, which nemo leaves out. `extra_keyboard`, `extra_kitty_keyboard` and
`extra_protection` are accepted and add nothing: nemo's emulator does not keep that state.

### TERM-FORMAT-008: Bounded rendering
Verification: unit
Source: nemo-choice. `format` MUST NOT hold the emulator for the time it takes to render: it takes a snapshot of the
rows (sharing the scrollback's rows, which never change once stored, and copying the screen's) and renders it
afterwards, one line at a time, straight into the output, without building an intermediate copy of the whole
history: each scrollback row is unpacked only while it is rendered, so a long line rendered under `unwrap`
holds one row at a time. Rendering stops as soon as the output passes a limit. With
`max_bytes` 0 or absent the limit is the size of one control message (1 MiB), since a longer output cannot fit in
the reply: it fails with `too_large` (`control response exceeds 1048576 bytes`) before the reply is encoded, as
TERM-FORMAT-002 describes. With a positive `max_bytes`, the limit is 64 MiB (67108864 bytes) of output; a longer
output fails with `too_large` (`format output exceeds 67108864 bytes`) and nothing is stored. Output within the
limit is the same as without one.

### TERM-ED-001: Erasing the display
Verification: unit
ED 2 (`CSI 2 J`) erases the screen in place: its rows do not move into the scrollback. ED 3 (`CSI 3 J`) erases
the scrollback and leaves the screen as it is. RIS (`ESC c`) erases the scrollback as well as the screen. Entering the alternate screen (modes 47, 1047, 1049)
leaves the cursor where it was. Source: observed.

### TERM-BLOB-001: block.method blob_read
Verification: unit
`blob_read {"id","offset","max_bytes"}` reads a stored result (a cut-short `format` reply, or a truncated `ports`
reply) and returns `{"id","data","total","eof"}`: `data` is the part from byte `offset` whose size, counted as in
TERM-FORMAT-002, is at most `max_bytes` (0 or absent means 49152, values above 983040 are lowered to it), never
ending inside a character and never empty while text remains; `total` is the result's length and `eof` whether
`data` reaches its end. An offset at or past the end gives empty `data` with `eof` true. An `id` of 0 or none reads
the newest result. A negative `offset` or `max_bytes` fails with `bad_request` (`offset N is negative`); an unknown
or expired id fails with `not_found` (`result N`), and reading the newest when there is none with `not_found`
(`no result is stored`).

### TERM-BLOB-002: Stored results
Verification: unit
Results belong to their block and are numbered from 1 in each block. A block keeps its 4 newest results (observed),
each for 5 minutes. Source: nemo-choice for the rest: a block also drops its oldest results while those it keeps
add up to more than 64 MiB, always keeping the newest; clipboard copies (TERM-CLIP-002) are bounded the same way,
separately.

### TERM-PWD-001: Reported working directory
Verification: unit
A program reports its directory with `OSC 7;VALUE` or `OSC 1337;CurrentDir=VALUE`. VALUE is kept as written (a
`file://` URL, a plain path or any other text) and announced as the block event `pwd_changed {"pwd","owner"}`, at
every report, repeats and empty values included; `owner` is the foreground process `{pid, name}`, left out when
it cannot be found. `pwd` returns `{"pwd","owner"}` for the last report: `pwd` is left out when empty, and `owner`
when unknown. RIS and the `reset` method forget the report (`pwd` then returns `{}`) without an event.
Source: observed; nemo coalesces `pwd_changed` like the events of TERM-RATE-001.

### TERM-TITLE-002: block.method title
Verification: unit
`title` returns `{"title","owner"}`: the last title a program set (TERM-TITLE-001), empty if none, and the owner
reported with it, left out when unknown. RIS and `reset` clear both.

### TERM-MODES-001: block.method modes
Verification: unit
`modes` returns `{"screen":"primary"|"alternate","modes":[…]}`, listing every tracked mode as
`{name,number,ansi,set,default}` (`ansi` and `default` left out when false), ANSI modes first, with the reference's
names and numbers. A mode nemo's emulator does not track reports its default.

### TERM-PORTS-001: block.method ports
Verification: unit
`ports` returns `{"status","ports","processes"}` for the listening TCP sockets of the block's processes: its
program, every descendant, and every process whose controlling terminal is the block's. Each port is
`{port,address,protocol:"tcp",first_seen_at,pid}`, one per address and port, sorted by port then address;
`address` is an IP literal (IPv4 mapped into IPv6 written as IPv4, `0.0.0.0` or `::` for any address, a zone as
an interface index) and `pid` the earliest started process holding the socket. `first_seen_at` is when nemo first
saw that address and port held by that process (RFC 3339, UTC, whole seconds). `processes` describes each pid named
in `ports` as `process` does (TERM-PROCESS-001), sorted by pid, taken when its first port was found. `status` is
`ok`, `partial` when some processes could not be examined, or `unsupported` (with empty lists) once the program has
exited. A reply with more than 2000 ports keeps the first 2000, the processes they name, `truncated: true`, and the
`id` of a stored copy of the whole reply (TERM-BLOB-001). Source: observed; the 2000 bound is nemo-choice.

### TERM-PORTS-002: ports_changed
Verification: unit
Source: nemo-choice for the timing. nemo looks at the ports when `ports` is called, at most every 2 s while the
block has output or input, and every 5 minutes otherwise. Whenever the ports or the processes holding them differ
from the previous look, the block event `ports_changed` carries the same object as `ports` (observed); nothing is
sent while there have never been any ports.

### TERM-INPUT-001: block.method input_mode
Verification: unit
`input_mode` returns `{"echo","canonical","signals"}` from the terminal's line discipline: the ECHO, ICANON and
ISIG flags, as the program last set them (also after it exited, while the block stays open).

### TERM-CLIP-001: Clipboard writes
Verification: unit
`OSC 52;SEL;BASE64` with SEL empty or one of `c p q s 0-7` stores the decoded text as a clipboard copy of the block
and emits `clipboard_written {"text","id","bytes"}`: `bytes` is the text's length and `text` is left out when the
text, as a JSON string with its quotes, would take more than 49152 bytes. A query (`?`), several selections at
once, empty data and data that is not base64 are ignored (observed). nemo watches OSC 52 bodies up to 4 MiB
(nemo-choice); longer ones are ignored.

### TERM-CLIP-002: block.method clipboard_read
Verification: unit
`clipboard_read {"id","offset","max_bytes"}` reads a clipboard copy as `blob_read` reads results (TERM-BLOB-001),
with its own numbering from 1 per block. A block keeps its 4 newest copies, each for one minute. The errors read
`clipboard write N` and `no clipboard write is stored`.

### TERM-THEME-001: block.method set_theme
Verification: unit
`set_theme {"background","foreground","cursor","palette","scheme"}` replaces the block's default colors and returns
`{}`. Colors are `RRGGBB` or `#RRGGBB`; empty keeps the built-in one. `palette` entries are `INDEX=COLOR` (spaces
around either part allowed, the first `=` splits) with INDEX 0-255. Errors are `bad_request`:
`NAME color "V" must be #RRGGBB or RRGGBB`, `palette entry "V" must use index=color`, `palette index "V" must be
0-255`, `palette color "V" must be #RRGGBB or RRGGBB` and `scheme "V" must be "light" or "dark"`. With no explicit foreground,
background or cursor, OSC 10 and 12 report white and OSC 11 reports #282c34. When one
or more are specified, use just those colors and let an omitted cursor follow the
foreground. Apply a restored theme before launching the shell. OSC 4 queries are answered from the colors the program set, else the theme's palette,
else the built-in palette, and the color scheme query (`CSI ? 996 n`) with `CSI ? 997 ; 1 n` (dark) or `; 2 n`
(light): `scheme` when set, else from the background's brightness, dark without one. Source: observed. nemo
applies a theme at once, whoever owns the block.

### TERM-CLEAR-001: block.method clear
Verification: unit
`clear` returns `{}`. On the main screen it drops the rows above the cursor's (they do not go to the scrollback),
so that the cursor's row becomes the top one, new rows at the bottom taking the current background, and erases the
scrollback; the cursor keeps its column. While the alternate screen is active it changes nothing. Source: observed.
nemo does it by passing escape sequences through the emulator and to attached clients: cursor home, delete as many
lines as the cursor's row number, cursor down and back up by that count, cursor back to its column, erase the
scrollback. Down and up leave the cursor on the region's top row when it started at or below that row, else on
row 1 (observed). A scrolling region or origin mode
the program set is left in place and acts on those sequences as on any output, as in the reference (observed): with
origin mode, home is the region's top, so the rows deleted are counted from there.

### TERM-RESET-001: block.method reset
Verification: unit
`reset` returns `{}` and resets the terminal as RIS does: screen, scrollback, modes and the alternate screen are
cleared, as are the reported directory and the title; the program keeps running and the size and the theme stay.
No event is emitted. Source: observed.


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
The PTY size follows the sizes clients ask for (TERM-RESIZE-005). A change
resizes the emulator first and then the PTY (TIOCSWINSZ), so the program's SIGWINCH sees a consistent
state. `block.method resize {columns, rows}` takes 1–65535 for each (else `bad_request`, "columns must be
between 1 and 65535", as observed); `block.method size` reports `{columns, rows, cell_width_px,
cell_height_px, owner, desired}`, `owner` being the owning client or null (TREE-OWNER-005) and `desired`
the sizes clients asked for (TERM-RESIZE-005). `resize` also takes the cell size in pixels, `cell_width_px` and
`cell_height_px`: both or neither, each at least 1 (else `bad_request`; nemo words the message its own way).
The last pair given is kept, reported by `size` and sent in the resize events of `rex.data.terminal.v1`
(DATA-TERM-004); until one is given it is 8×16. Programs see it too (observed): the PTY's size carries
the text area in pixels (columns × cell width, rows × cell height, from the first 80×24), and the
emulator answers `CSI 14 t` with `CSI 4 ; height ; width t` in pixels, `CSI 16 t` with
`CSI 6 ; cell height ; cell width t`, and `CSI 18 t` and `CSI 19 t` with `CSI 8 ; rows ; columns t` and
`CSI 9 ; rows ; columns t`. Mode 2048 sends `CSI 48 ; rows ; columns ; height ; width t` when it is set
and on every resize. `CSI 5 n` is answered `CSI 0 n` with either engine.

### TERM-RESIZE-005: Sizes clients ask for
Verification: conformance
Source: rex-observed (Rex 1.0.1). Every `block.method resize` from a client is kept as that client's desired
size, replacing its earlier one; `size` lists them in `desired` as `{client_id, columns, rows, updated_at}`,
latest first (`updated_at` in the form of `connected_at`). The resize is applied only when the caller owns
the block or the block has no owner. When a block passes to another owner (TREE-OWNER-005, TREE-OWNER-006,
TREE-OWNER-007) that asked for a size, that size is applied: before `session.own_block` or
`session.disown_block` replies when one of them made the change, and shortly after a change made by a client
leaving or coming back. A client's desired sizes are dropped when it leaves the session; a lost client keeps
them. A resize asked for by no connection (the configuration file) is applied and not kept. The RESIZE
frames of nemo's own data stream are resizes asked for by the ticket's client (ATTACH-SIZE-001); once that
client has left the server, or left the block's session without following every session, they are ignored.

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
scrollback. When the height grows with the cursor on the bottom row, rows come back from the scrollback,
as many as it holds, and blank rows make up the rest; with the cursor on any other row, blank rows are added
at the bottom and the cursor keeps its row (observed, `resize-height`). The alternate screen is not
reflowed: it is cut or padded and its soft wraps are dropped when the width changes.

### TERM-RESIZE-004: Reflow cost
Verification: unit
Source: nemo-choice. A resize MUST cost time and memory in proportion to what the emulator keeps afterwards (the
screen and at most a full scrollback at the new size), not to the length of the scrollback divided by the new
width. Lines are wrapped anew from the newest backwards, and the work stops once the new screen and a full
scrollback exist; for a line that crosses that point only the rows that are kept are built, after counting its
rows without storing them. The result is the same as wrapping every line: the same rows, soft wraps, cursor and
pending-wrap state (TERM-RESIZE-003).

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
`send-key --action ACTION` sends only ACTION (`press`, `release` or `repeat`) for each key, instead of the usual press-then-release pair. Any other value is a usage error (exit 2), found before connecting.

### TERM-CAPTURE-001: capture
Verification: conformance
`capture` (and `block capture`, CLI-IO-001) prints a block's output, adding a newline when the output is not
empty and does not end with one; `--format` is `text`, `html` or `vt`, and `--trim` and `--unwrap` are passed
through. The block is resolved as other block commands resolve it, `-w` included (CLI-IO-002). It sends one
`format` request with `format` and `max_bytes: 983040`, adding `trim` and `unwrap` only when they are set; while
the reply carries an `id`, it calls `blob_read {id, offset, max_bytes: 983040}` with the offset at the bytes
received so far, until `eof` (observed through tools/sockproxy).
