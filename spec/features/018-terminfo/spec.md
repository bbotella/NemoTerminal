# 018: terminal type (`nemo terminfo`)

Status: implemented. Source: rex-observed (Rex 1.0.1, `rex terminfo …` run with a throwaway `HOME`, an
isolated server and an `ssh` wrapper on `PATH` that reads `$HOME/.ssh/config`) unless stated.

nemo carries a terminfo entry of its own, named `xterm-rex` like the reference's, so that programs in a
pane can learn what the pane really supports. A pane gets that name only where it is safe: the entry must
be installed for the account, and ssh must not pass the name on to hosts that lack it. Everything else
gets `xterm-256color`. `nemo terminfo setup` prepares an account, `remove` takes the ssh part back,
`status` explains the choice and `show` prints the entry's source.

`terminfo host` (installing the entry on other machines over ssh, and the list of such hosts) and the
machine-wide `--system` variants stay outside phase 0 (DEV-025): they need root or a remote host.

## The entry

### TI-ENTRY-001: What the entry describes
Verification: unit
Source: nemo-choice. The entry is nemo's own text, written from what nemo's VT engine (`internal/vt` over
`third_party/cvt`) and key encoder (`internal/keyenc`) do; it is never a copy of the reference's. Every
string capability it lists MUST be acted on by the engine as the capability means (cursor motion,
erasing, scrolling regions, left and right margins, character attributes including italic,
strikethrough, curly and other underline styles and underline colour, 256 and 24-bit colours, palette
changes, the alternate screen, the line-drawing set, cursor shape and colour, titles, the clipboard
through the server, bracketed paste, focus reporting, SGR mouse reporting, synchronized output, device
attribute and cursor position replies), and every key capability MUST equal the bytes the key encoder
sends for that key. Things the engine does not do are left out: insert mode, a visible bell, the soft
reset, overline, version queries, keypad transmit mode (cursor keys are always the normal-mode `CSI A`…
`CSI D`), meta mode and the direct-colour `RGB` flag. The entry compiles with `tic -x` without warnings.

### TI-ENTRY-002: Names
Verification: unit
The entry's names are `xterm-rex` (first, the name panes get) and `nemo`. Compiling it produces one file
per name.

### TI-SHOW-001: `terminfo show`
Verification: conformance
`nemo terminfo show` prints the entry's source unchanged and exits 0, without a server. Its first line that
is neither blank nor a comment starts with `xterm-rex|`. Extra arguments are a usage error (exit 2).

## Choosing the TERM of a pane

### TI-FIND-001: Where the entry is looked for
Verification: unit
The entry is installed when a regular file named `xterm-rex` exists under its first letter (`x/`) or the
hex code of that letter (`78/`) in one of these directories, in this order: `~/.terminfo`, each directory
of `$TERMINFO_DIRS` (empty parts skipped), `/etc/terminfo`, `/lib/terminfo`, `/usr/share/terminfo`,
`/usr/lib/terminfo`, `/usr/local/share/terminfo`. `$TERMINFO` is not consulted (observed).

### TI-PICK-001: The rule
Verification: unit
The TERM of new panes is:
1. the value of `NEMO_TERM`, else `REX_TERM`, when it is set, not empty and not `auto`, used as given
   without checking that such an entry exists (observed: `REX_TERM=nonexistent` is handed out);
2. otherwise `xterm-256color` when the entry is not installed (TI-FIND-001);
3. otherwise `xterm-rex` when no `ssh` program is on `PATH` (no program could take the name to another machine) or when
   the guard is in effect (TI-GUARD-003);
4. otherwise `xterm-256color`.
`COLORTERM=truecolor` is set in every case (TERM-ENV-001).

### TI-PICK-002: Decided once, by the server
Verification: manual
The server applies the rule once, when it starts, from its own environment (`HOME`, `PATH`,
`XDG_CONFIG_HOME`, `TERMINFO_DIRS`, `NEMO_TERM`/`REX_TERM`), and logs the result. A `setup` or `remove` run
after that changes nothing for that server (observed: not after 15 s either); `NEMO_TERM`/`REX_TERM` in a
client's environment has no effect. Check: start a server with a fresh `HOME`, run `nemo terminfo setup`,
create a pane and print `$TERM` (still `xterm-256color`); restart the server and create another pane
(`xterm-rex`). The conformance scenario `terminfo-setup` checks the first half.

### TI-PICK-003: The override reaches panes
Verification: unit
`NEMO_TERM` and `REX_TERM` from the server's environment are passed on to panes, unlike the other
`NEMO_*`/`REX_*` variables (TERM-ENV-001), so a server started inside a pane makes the same choice
(observed for `REX_TERM`).

## The ssh guard

### TI-GUARD-001: The guard file
Verification: unit
The guard is ssh configuration in nemo's configuration directory, `$XDG_CONFIG_HOME/nemo/ssh_config`, else
`~/.config/nemo/ssh_config` (nemo-choice for the directory name, DEV-002; the reference uses `rex`). It
starts with comment lines saying that nemo generates it, then holds one `Match` block that holds only
when the local `TERM` is `xterm-rex` (an `exec` condition run through `/bin/sh`) and sets
`SetEnv TERM=xterm-256color`. Outside such a pane it matches nothing. The file is `current` when it equals
what setup would write now, `stale` when it differs and `missing` when absent.

### TI-GUARD-002: Hosts with the entry
Verification: unit
The file `terminfo-hosts` next to the guard lists hosts known to have the entry, one per line; blank lines,
lines starting with `#` and lines with spaces, commas, quotes or ssh pattern characters are ignored. When
it lists hosts, the `Match` block starts with `host !H1,!H2,…,*` so that those hosts keep `xterm-rex`.
nemo does not write this file in phase 0 (it is `terminfo host`'s, DEV-025); setup copies a hand-written
one into the guard.

### TI-GUARD-003: Is the guard in effect?
Verification: unit
The guard is in effect when `ssh -G -- nemo-guard-probe.invalid`, run with `TERM=xterm-rex` and the
server's `HOME` and `PATH`, prints a `setenv` line whose `TERM` is `xterm-256color`. The probe never
connects anywhere. `ssh -V` gives the client's version; a client older than OpenSSH 7.8 cannot read
`SetEnv`. When the guard is not in effect, the guard file is also tried alone (`ssh -G -F COPY`, with a
throwaway copy in the temporary directory) to tell a wrong guard from one that something read earlier
overrides.

## Commands

### TI-SETUP-001: `terminfo setup`
Verification: unit
`nemo terminfo setup [--entry-only] [--dry-run] [--json]` performs, in order, the entry step
(TI-SETUP-002), the guard step (writes the guard unless it is `current`), the Include step
(TI-SETUP-003) and the check (TI-SETUP-004), and reports one status per step: entry `installed`,
`already installed` or (dry run) `would install`; guard `written` (also in a dry run) or
`already current`; Include `added`, `already first` or `not first`. `--json` prints
`{"dry_run","entry":{"directory","status"},"guard":{"path","status"},"include":{"config_file","status",
"comment_line","include_line"},"verification":{"downgrade_in_effect","ssh_version","ssh_supports_setenv",
"message"}}`, leaving out the steps not taken. The text form prints one line per step in that order (a
first line when it is a dry run), then the check's message when it passed. It needs no server. Running it
again only repairs what is missing.

### TI-SETUP-002: Installing the entry
Verification: unit
The entry is compiled with `tic -x -o DIR` into a temporary directory (`TERMINFO` cleared), and each file
tic makes is copied to `~/.terminfo/L/NAME` and `~/.terminfo/HH/NAME` (first letter and its hex code), so
that both the letter layout of Linux and the hex layout of macOS find it (observed: the reference writes
both). Directories are made 0755 and files 0644, through a temporary file and a rename. The step is
`already installed` when every file already has those bytes. Without `tic` on `PATH` the command fails
(exit 1) naming the ncurses package and the `nemo terminfo show | tic -x -` alternative (nemo-choice: the
reference carries its own compiler).

### TI-SETUP-003: The Include line
Verification: unit
`~/.ssh/config` gets two lines at its top: a comment naming `nemo terminfo setup` and `nemo terminfo
remove`, then `Include "GUARD"` with the guard's absolute path; everything else in the file stays as it was.
The file is created 0600 (its directory 0700) when missing, keeps its mode otherwise, and is written
through a symbolic link rather than replacing it. An Include line already present is `already first` when
no other setting precedes it and `not first` otherwise; setup never moves it, and the text form says to
move it to the top, because ssh uses the first `SetEnv` it reads.

### TI-SETUP-004: Checks and failures
Verification: unit
After writing, setup runs the probe of TI-GUARD-003. When the guard is in effect, or no ssh is on `PATH`,
the check passes; otherwise setup prints its steps and fails (exit 1) saying that a `SetEnv` read before the
Include line is the usual cause (observed, also when the Include line is `not first`). An ssh older than
OpenSSH 7.8 stops setup after the entry step, failing with that reason. `--entry-only` does only the entry
step and no check. With `--dry-run` nothing outside the temporary directory is written and no check runs.

### TI-REMOVE-001: `terminfo remove`
Verification: unit
`nemo terminfo remove [--dry-run] [--json]` deletes the Include line (and the comment line just above it)
from `~/.ssh/config`, leaving every other line, even when the file ends up empty, then deletes the guard
file. Statuses are `removed` or `absent` (`removed` also in a dry run); the JSON has `dry_run`, `guard` and
`include` as for setup. The text form prints the Include step, the guard step and a line saying the entry
stays. The entry and the hosts file are never removed. Removing with nothing installed succeeds (exit 0).

### TI-STATUS-001: `terminfo status`
Verification: unit
`nemo terminfo status` changes nothing and exits 0. It prints `term: TERM (REASON)` for the automatic
rule, then `entry:` (the file found, or a line saying it is missing followed by one `searched: DIR` line
per directory), `ssh:` (path and version, or that there is none), `guard:` (path and state), `include:`,
`hosts:` and `downgrade:` lines; when `NEMO_TERM` or `REX_TERM` forces a type, a line named after the
variable gives it. A blank line, a conclusion starting with `Ready` or `Not ready`, a `Fix it with:` line
when not ready, and a note that a running server chose when it started follow. Inside a pane it adds the
pane's TERM. The wording is nemo's own (DEV-015).

### TI-STATUS-002: `terminfo status --json`
Verification: unit
The JSON report has `term`, `reason`, `entry` (`""` when missing), `searched`, `guard` (`active`, `absent`
or `no-ssh-client`), `guard_detail`, `ssh_client`, `ssh_version`, `ssh_supports_setenv`, `guard_file`,
`guard_file_state`, `include_file`, `include_line` (`missing`, `already first` or `not first`),
`hosts_file`, `hosts` (`null` when none), `downgrade_in_effect`, `guard_works_alone`, `auto_term`,
`auto_reason`, `mode` (the override's value, `""` when unset), `mode_var`, `conclusion` and `fix`. The
reference's fields about the machine-wide guard, guards from other tools and `sudo` are not reported
(DEV-025).

### TI-CLI-001: The command tree
Verification: unit
`nemo terminfo` without a subcommand prints its help and exits 0; its subcommands are `status`, `setup`,
`remove` and `show`, and it is listed under "Other" in the root help, before `skill`. Unknown subcommands
and arguments are usage errors (exit 2). None of the subcommands talks to a server.
