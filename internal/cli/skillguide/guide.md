# nemo

nemo is a terminal multiplexer: a background server keeps terminals alive, and the `nemo` command
creates, arranges, drives and reads them. This guide explains how to use it from an agent.

## Choose a section

Read `nemo skill show AREA` for one task, or `nemo skill show --full` for every section.
Any command accepts `--skill` to display guidance before running the command.

| Area | Task |
| --- | --- |
| run | Launch commands and wait for completion |
| blocks | Inspect windows, send input and read output |
| clients | Select a client and run an action |
| hosts | Find servers and place a block |
| forward | Connect two ports |
| files | Browse, open and copy files |
| api | Look up and call a method |
| events | Monitor changes |

## The words nemo uses

| You may hear | nemo calls it | Typical command |
| --- | --- | --- |
| workspace, project session | **session** | `nemo new NAME`, `nemo ls` |
| tab | **window** (a tab inside a session) | `nemo window new NAME`, `nemo run -- CMD` |
| pane, terminal, split | **block** (a pane inside a window) | `nemo split`, `nemo block ls` |

Each object is identified by a full ID (`session:…`, `window:…`, `block:…`). Commands that create something
print the new IDs; keep them and pass them back later instead of guessing.

## Finding out where you are

When nemo starts a program in a pane it sets these variables in the program's environment:

- `NEMO_BLOCK`: the full ID of that pane (also exported as `REX_BLOCK`).
- `NEMO_SESSION`: the session that held the pane when it started (also `REX_SESSION`).
- `NEMO_SERVER`: the server address (also `REX_SERVER`).

If `NEMO_BLOCK` is set, you are running inside nemo, and commands act on your own session by default.
Pass `-b "$NEMO_BLOCK"` when you mean your own pane. `nemo whoami --json` reports the connection and,
from inside a pane, your session, window and block. When neither variable is set you are outside nemo:
list sessions with `nemo ls --json` and pick the one the request is about, or ask the user.

## Choosing a target

- `-s SESSION` picks a session, `-b BLOCK` picks a pane. Without `-s`, commands use the session that
  holds `$NEMO_BLOCK` (or `$NEMO_SESSION`); a full block ID also identifies its session.
- Targets accept a full ID, a case-insensitive label, a window number counted from 1, or an ID suffix
  of 4 or more characters. Panes are never addressed by number.
- When a target matches nothing or more than one object, the command changes nothing and exits with
  code 3. Prefer full IDs once you have them.
- If the user names a session, tab or pane, use that name even if it is not where you are running.
  "Here" or "next to you" means your own session and `$NEMO_BLOCK`.

## Looking around

```sh
nemo ls --json                  # sessions
nemo session inspect --json     # windows, their panes and the focused pane of your session
nemo window ls --json           # windows (tabs) of a session
nemo block ls --json            # panes of a session
nemo block inspect BLOCK --json # one pane, with the methods it supports
```

## Creating things

Options go before `--`; the program and its arguments go after it, as separate words. Use
`-- sh -c '…'` when you need pipes or `&&`.

```sh
nemo new build --json                       # a new session named "build" with one window
nemo window new build -- make watch        # a new tab running a program
nemo run --label tests -- make test         # run a program in a new tab, print its pane ID
nemo run --wait -- make test                # same, then wait and exit with the program's status
nemo split -b "$NEMO_BLOCK" --split right --ratio 30 -- top
```

- `--split` takes `left`, `right`, `above` or `below`; `--ratio N` gives the new pane N percent.
- New tabs and panes take the focus. Pass `--focus=false` for work in the background.
- `-c DIR` (`--cwd`) sets the working directory; `--env NAME=VALUE` or `--env NAME` passes variables.
- `--keep-open` leaves the pane on screen after the program exits, so its output can still be read.
- `--json` prints the reply, which holds the new `block_ids` (and `window_id` for a new tab).

## Other block types

Use `nemo block types --json` to find the registered flavors and their option schemas.
`nemo block new -s SESSION --label files com.superlogical.fs.browser '{"working_dir":"~"}'`
opens a directory in a split. Use `nemo block inspect -s SESSION files` to find available
methods and keys. Read `nemo skill show files` for the viewer and file copies, or
`nemo skill show hosts` for running a block on another host.

## Typing and reading

```sh
nemo send -b BLOCK --submit 'git status'  # sends a line including Enter
nemo send -b BLOCK 'git status'     # types text; it does not press Enter
nemo send-key -b BLOCK enter        # presses a key
nemo send-key -b BLOCK ctrl+c       # keys with modifiers: ctrl+, alt+, shift+, cmd+
nemo capture -b BLOCK --trim        # the pane's screen and scrollback as text
nemo capture -b BLOCK --unwrap      # rejoin soft-wrapped rows
```

Check the active program before sending input. For an existing shell, use `send --submit`
once and then `capture` until the expected output appears.

## Waiting and following

```sh
nemo wait BLOCK                   # waits for the pane's program to end; exits with its status
nemo wait BLOCK --for 30s         # gives up after 30 seconds with exit code 1
nemo events -s SESSION --json     # one JSON event per line, until interrupted
```

`wait` returns at once if the program has already ended. Use `events` to react to windows and panes
being created, focused, resized or closed. Do not wait on editors, shells or servers that never end.

## Changing and closing

```sh
nemo focus TARGET                 # focus a window or a pane
nemo zoom -b BLOCK                # toggle a pane filling its tab
nemo window rename WINDOW NAME
nemo block rename BLOCK NAME
nemo block close BLOCK            # closes the pane and ends its program
nemo window close WINDOW
nemo kill SESSION                 # destroys a whole session
```

Close only what you opened, unless the user asks otherwise. Never stop the nemo server or kill sessions
you did not create without being asked.

## Showing terminals to the user

- `nemo attach -b BLOCK` shows one pane in the current terminal; `Ctrl-]` detaches and leaves the pane
  running.
- `nemo ghostty -s SESSION` (macOS) mirrors a session in Ghostty: each window becomes a Ghostty tab and
  each pane a Ghostty split. The panes keep running when Ghostty closes.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | success |
| 1 | failure (for `wait`, also a timeout or the program's own status) |
| 2 | bad usage: unknown flag or wrong arguments |
| 3 | no match, or more than one match, for the target |
| 4 | no connection to a server |
| 130 | interrupted |

## Good habits

- If a command timed out, check the state before retrying: it may have worked, and retrying could open
  duplicate tabs.
- `nemo --help` and `nemo COMMAND --help` list every option of the installed version.
- The `rex` command names and `REX_*` variables work too; nemo accepts them for compatibility.
{{SESSION_NAMING}}