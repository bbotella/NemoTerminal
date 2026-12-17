# 018: terminal type (`nemo terminfo`)

Status: implemented. Source: rex-observed (Rex 1.0.1, `rex terminfo …` run with a throwaway `HOME`, an
isolated server and an `ssh` wrapper on `PATH` that reads `$HOME/.ssh/config`) unless stated.

nemo carries a terminfo entry of its own, named `xterm-rex` like the reference's, so that programs in a
pane can learn what the pane really supports. A pane gets that name only where it is safe: the entry must
be installed for the account, and ssh must not pass the name on to hosts that lack it. Everything else
gets `xterm-256color`. `nemo terminfo setup` prepares an account, `remove` takes the ssh part back,
`status` explains the choice and `show` prints the entry's source.

Because the reference installs an `xterm-rex` of its own under the same name and in the same place, nemo
marks its build (TI-ENTRY-003) and never replaces an entry it did not write unless told to
(TI-SETUP-005); while such an entry is installed, nemo's panes get `xterm-256color` (TI-PICK-004).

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

### TI-ENTRY-003: nemo's build is marked
Verification: unit
Source: nemo-choice. The entry carries the extended string capability `Nemo`, whose value is the entry's
revision (`1` today; raised whenever the entry changes in a way worth telling apart). It describes no
terminal feature, and programs ignore it. A compiled file is nemo's when its extended capabilities, read
in the compiled format of term(5) (the legacy one or the one with 32-bit numbers), include `Nemo`;
anything else that exists under the name (another program's build, a file that is not an entry, a
directory) is another program's. Comparing bytes with nemo's own build is not enough, because each `tic`
version lays the file out differently. The marker survives `tic -x` of the ncurses shipped with macOS
(6.0) and of ncurses 6.x, and `infocmp -x` prints it. Inside one terminfo directory a name is nemo's only
when every layout file of it that exists (`x/` and `78/`, TI-FIND-001) is nemo's.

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
3. otherwise `xterm-256color` when the entry found is not nemo's (TI-ENTRY-003, TI-PICK-004);
4. otherwise `xterm-256color` when an `ssh` run did not answer in time (TI-GUARD-004);
5. otherwise `xterm-rex` when no `ssh` program is on `PATH` (no program could take the name to another machine) or when
   the guard is in effect (TI-GUARD-003);
6. otherwise `xterm-256color`.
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

### TI-PICK-004: Another program's `xterm-rex`
Verification: unit
Source: nemo-choice. When the `xterm-rex` found first (TI-FIND-001) is not nemo's, which is the case on an
account where the reference installed its own, new panes get `xterm-256color`. Programs in a pane read
whatever entry the name finds, and the reference's lists things nemo's engine and key encoder do not do
(DEV-044): with keypad transmit mode (`smkx`/`rmkx`), full-screen programs switch to application cursor
keys and then wait for `ESC O A`, while nemo always sends `CSI A`, so arrow keys stop working in editors
and pagers; with insert mode (`smir`/`rmir`), curses inserts characters by entering a mode nemo ignores,
which garbles the line being edited; `flash`, kitty keyboard flags and version queries go unanswered.
`xterm-256color` promises less than nemo's own entry, but nothing nemo lacks. `NEMO_TERM` or `REX_TERM`
still wins (TI-PICK-001), so a user can opt into the other entry knowingly.

## The ssh guard

### TI-GUARD-001: The guard file
Verification: unit
The guard is ssh configuration in nemo's configuration directory, `$XDG_CONFIG_HOME/nemo/ssh_config`, else
`~/.config/nemo/ssh_config` (nemo-choice for the directory name, DEV-002; the reference uses `rex`). It
starts with comment lines saying that nemo generates it, then holds one `Match` block that holds only
when the local `TERM` is `xterm-rex` (an `exec` condition run through `/bin/sh`) and sets
`SetEnv TERM=xterm-256color`. Outside such a pane it matches nothing. The file is `current` when it equals
what setup would write now, `stale` when it differs and `missing` when absent.

Once the Include line is in place, ssh evaluates that condition on every invocation from any shell, in a
pane or not, by starting `/bin/sh -c 'test x$TERM = xxterm-rex'`. That costs one short shell process per
ssh run and is safe: the shell only expands `$TERM` as one word for `test` and never evaluates its value,
so a hostile `TERM` cannot run anything, and the command has no `%` tokens for ssh to expand. It also
holds for shells whose `TERM` is another program's `xterm-rex` (TI-PICK-004), which need the same
protection.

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

### TI-GUARD-004: ssh gets two seconds
Verification: unit
`ssh -G` evaluates the user's whole ssh configuration and so runs their own `Match exec` commands (it
still connects nowhere), and the server waits for it when it starts. Each run of `ssh -V` and `ssh -G`
MUST therefore end within 2 seconds: past that, ssh is killed, its output is no longer waited for, and the
guard counts as not in effect. The server then gives panes `xterm-256color` (TI-PICK-001) and logs a
warning naming the timeout; `status` reports it (`ssh_timed_out`, a conclusion starting with
`Not ready: ssh -G did not answer`), and `setup` fails its check with that reason. `tic` gets 10 seconds.

## Commands

### TI-SETUP-001: `terminfo setup`
Verification: unit
`nemo terminfo setup [--entry-only] [--force] [--dry-run] [--json]` performs, in order, the entry step
(TI-SETUP-002, TI-SETUP-005), the guard step (writes the guard unless it is `current`), the Include step
(TI-SETUP-003) and the check (TI-SETUP-004), and reports one status per step: entry `installed`,
`already installed`, (dry run) `would install`, or `other entry kept` (TI-SETUP-005); guard `written`
(also in a dry run) or `already current`; Include `added`, `already first` or `not first`. `--json` prints
`{"dry_run","entry":{"directory","status","kept","saved"},"guard":{"path","status"},"include":{"config_file","status",
"comment_line","include_line"},"verification":{"downgrade_in_effect","ssh_version","ssh_supports_setenv",
"message"}}`, leaving out the steps not taken and empty `kept`/`saved` lists. The text form prints one line per step in that order (a
first line when it is a dry run), then the check's message when it passed. It needs no server. Running it
again only repairs what is missing.

### TI-SETUP-002: Installing the entry
Verification: unit
The entry is compiled with `tic -x -o DIR` into a temporary directory (`TERMINFO` cleared), and each file
tic makes is copied to `~/.terminfo/L/NAME` and `~/.terminfo/HH/NAME` (first letter and its hex code), so
that both the letter layout of Linux and the hex layout of macOS find it (observed: the reference writes
both). Directories are made 0755 and files 0644, through a temporary file and a rename. The step is
`already installed` when every file already has those bytes. A file that is nemo's (TI-ENTRY-003) but
differs, for instance one from an older revision or another `tic`, is replaced without asking. Without `tic` on `PATH` the command fails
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

### TI-SETUP-005: Another program's entry
Verification: unit
Source: nemo-choice. For each name of the entry, when a file of that name in `~/.terminfo` (either layout)
is not nemo's (TI-ENTRY-003), setup writes neither layout of that name and lists those files under `kept`;
the entry status is then `other entry kept`, and the text form names each kept file as a different
`xterm-rex` nemo did not write (probably the reference's), says that programs started with
`TERM=xterm-rex` use it, so panes get `xterm-256color`, and that `--force` replaces it. The other names
(`nemo`) are still installed, and the guard, Include and check steps still run and decide the exit
status: the guard keys on the `TERM` of the calling shell, not on whose entry it is, so it protects
shells using the other entry as well, and it is ready should the user later pass `--force`.

With `--force`, each such file is first copied, bytes unchanged and mode 0644, to `FILE.orig` next to it
(listed under `saved`), then replaced as in TI-SETUP-002. An alias of the other entry under
`~/.terminfo` (such as `rex`) that is a symbolic link to a replaced file is turned into a copy first, so
it keeps naming the other entry; nemo never writes or deletes the other entry's own names. When
`FILE.orig` already exists, setup fails (exit 1) before writing any entry file and asks the user to move
one of the two away: a saved original is never overwritten. In a dry run `saved` lists the copies that
would be made.

### TI-REMOVE-001: `terminfo remove`
Verification: unit
`nemo terminfo remove [--dry-run] [--json]` deletes the Include line (and the comment line just above it)
from `~/.ssh/config`, leaving every other line, even when the file ends up empty, then deletes the guard
file. Statuses are `removed` or `absent` (`removed` also in a dry run); the JSON has `dry_run`, `guard` and
`include` as for setup. The text form prints the Include step, the guard step and a line saying the entry
stays. The entry and the hosts file are never removed. Removing with nothing installed succeeds (exit 0).

### TI-REMOVE-002: Putting a saved entry back
Verification: unit
Source: nemo-choice. Without any `FILE.orig` under `~/.terminfo` for the entry's names, remove leaves
`~/.terminfo` untouched and its JSON has no `original` field. With one, after the ssh steps, remove
renames each `FILE.orig` back to `FILE` when `FILE` is nemo's or missing, then deletes nemo's file of the
same name in a layout directory that holds no saved copy, so that both layouts lead to the restored
entry; the text form names each file put back and each deleted, instead of the line saying the entry
stays. When `FILE` is not nemo's any more (another program reinstalled its entry since), both are left
as they are and the copy is reported as left. The JSON gets `"original":{"status","restored","left",
"deleted"}` with status `restored` when something was put back and `absent` otherwise. A dry run reports
the same and changes nothing.

### TI-STATUS-001: `terminfo status`
Verification: unit
`nemo terminfo status` changes nothing and exits 0. It prints `term: TERM (REASON)` for the automatic
rule, then `entry:` (the file found, or a line saying it is missing followed by one `searched: DIR` line
per directory), `ssh:` (path and version, or that there is none), `guard:` (path and state), `include:`,
`hosts:` and `downgrade:` lines; when `NEMO_TERM` or `REX_TERM` forces a type, a line named after the
variable gives it. When the entry found is not nemo's, the `entry:` line says it is a different
`xterm-rex` that nemo did not write (probably the reference's), and a second `entry:` line says that
programs started with `TERM=xterm-rex` use it and that panes get `xterm-256color`. A blank line, a
conclusion starting with `Ready` or `Not ready`, a `Fix it with:` line when not ready (for another
program's entry, `nemo terminfo setup --force` with the caveat that nothing else may need it), and a note
that a running server chose when it started follow. Inside a pane it adds the
pane's TERM. The wording is nemo's own (DEV-015).

### TI-STATUS-002: `terminfo status --json`
Verification: unit
The JSON report has `term`, `reason`, `entry` (`""` when missing), `entry_owner` (`nemo`, `other`, or `""`
when missing), `searched`, `guard` (`active`, `absent`
or `no-ssh-client`), `guard_detail`, `ssh_client`, `ssh_version`, `ssh_supports_setenv`, `ssh_timed_out` (TI-GUARD-004), `guard_file`,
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
