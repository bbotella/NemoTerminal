# 019: remote hosts over SSH

Status: implemented, except `-H` (below), which waits for the reference. Source: rex-observed (Rex 1.0.1,
run against a private `sshd` on 127.0.0.1 whose sessions get an empty environment, with an `ssh` wrapper
on `PATH` that logs each command line) unless stated.

A client reaches a server on another machine with an `ssh://` address. Nothing new listens on the network:
the system's own `ssh` logs in with the user's keys, agent and configuration, finds or starts the far
server, and forwards a local Unix socket to the far one. With Windows, the CLI
uses SSH standard input and output instead (024, WIN-SSH-001). Everything after
that is the ordinary protocol.

Every server also keeps a host list: other servers, by label, that clients can reach; `nemo hosts` manages
your home server's list and `-S LABEL` reaches a host by its label. `terminfo host` compiles xterm-rex wherever
you ssh to and keeps the list the guard reads. `server install` makes systemd start the server, here or, over ssh, on another Linux machine. Running a block on
another host (`-H`) waits for a reference release that has it: 1.0.1, the one nemo is checked against,
has neither the flag nor a `host` member in its methods.

## Starting a server

### CLI-START-001: `server start`
Verification: conformance
`nemo server start` starts a detached server on the default socket unless one already answers there, and
succeeds either way; options for the server (`--state-dir`, `--config`, `--exit-empty`, `--restore`,
`--log-level`) apply only to a server it starts. It prints the endpoint and the server's pid; with
`--json` it prints what `server status --json` prints, plus `started`: whether this command started the
server. For any other socket it starts nothing, and fails as other commands do (CLI-CONN-001).
`server status` never starts a server.

## The address

### SSH-ADDR-001: `ssh://` addresses
Verification: unit, conformance
`-S`, `NEMO_SERVER` and `REX_SERVER` take `ssh://[USER@]HOST[:PORT][/SOCKET]`. USER and PORT default as
ssh's own configuration says; HOST may be a name from that configuration. A password, a query or a
fragment is refused. With SOCKET, the client goes to the server listening on that path on the far machine;
without it, to the far user's own server (SSH-FIND-001).

## Finding the far server

### SSH-FIND-001: One ssh run finds or starts a Unix server
Verification: unit, conformance
Without a SOCKET, and with none remembered (SSH-FIND-003), the client runs ssh in batch mode, with
forwarding of the agent and of ports turned off, and a command for `sh` on the far side. That command runs
the first program found (SSH-FIND-002) as `server start --json`, or as `server status --json` when
`NEMO_AUTOSTART`, else `REX_AUTOSTART`, is set there to anything but empty, `1`, `t`, `T`, `true`,
`TRUE` or `True`. The `endpoint` of the JSON it prints, a `unix://` address, is the far socket.

### SSH-FIND-002: Which program runs there
Verification: unit, conformance
Source: nemo-choice. The far side tries, in order, `nemo` on the PATH that ssh gives commands,
`~/.local/bin/nemo`, `rex` on that PATH, `~/.local/bin/rex`, and the CLI inside the reference's macOS
application, so a nemo client also reaches a machine where only the reference runs. (The reference tries
only its own program, in the last three places.)

### SSH-FIND-003: The far socket is remembered
Verification: unit, conformance
The far socket found for an address is kept, in `ssh/sockets.json` under the runtime directory, and later
connections to that address go straight to the forward (SSH-FWD-001). When the handshake through a
remembered socket fails, the client forgets it, finds the server again as SSH-FIND-001 says, and tries
once more; that also starts the far server again if it stopped and autostart allows.
When a deadline applies, a silent listener at a cached address MUST leave
time for rediscovery. Only the speculative WebSocket handshake uses half of
the remaining time. An explicit path or a fresh address has the full
remaining time. Source: nemo-choice.

## The forward

### SSH-FWD-001: A local Unix socket leads to the far one
Verification: unit, conformance
The client runs ssh forwarding a new socket (mode 0600) to the far socket, with no control master and
keep-alives every 15 s, waits until the local socket accepts, and then speaks the protocol through it. The
socket is made in `ssh/` under the runtime directory, which must be a directory of the user's own that no
one else can enter (mode 0700, not a link); otherwise the client refuses to use it. The control connection
and every data connection of that client go through the same forward, which ends when the control
connection does, and also when the client ends in any other way, killed included: ssh runs
`cat >/dev/null` on the far side with its input piped from the client, so the far command, and ssh with
it, end once the pipe closes. Source: nemo-choice for that (the reference runs `ssh -N`, which outlives a
killed client). ssh asks nothing on the terminal: it runs in batch mode, in a session of its own.

## Errors

### SSH-ERR-001: What goes wrong, said plainly
Verification: conformance
Every failure of the ssh transport exits 4 and begins `connecting to ssh://…:`, followed by one of: ssh
could not connect to the host (with ssh's last line of error); neither nemo nor rex was found there;
no server is running there and none was started (autostart off, with the far side's error); the far server
did not say where it listens; or no server answered through the forward. Messages are nemo's own.

## The host list

### HOSTS-LIST-001: `hosts.list`
Verification: conformance
`hosts.list` answers `{hosts, hash, diagnostics?}`. `hosts` holds the hosts declared in init.lua (each as
`{id, label, endpoints, icon?, source}`, `source` being the declaring `FILE:LINE`) that no stored host
replaces and none was removed, and the hosts stored with `hosts.put`, each exactly as it was stored. They
are sorted by label, ignoring case. `diagnostics`, left out when empty, holds a warning for each declaration
left out (HOSTS-DECL-002).

### HOSTS-LIST-002: The hash
Verification: conformance
`hash` is the hex SHA-256 of `hosts` written as compact JSON (Go's encoding: `<`, `>` and `&` escaped),
`[]` when there are none. Every answer of `hosts.put` and `hosts.remove` carries the list's hash after the
call.

### HOSTS-DECL-001: `rex.host{…}`
Verification: conformance
In init.lua only, `rex.host{label=, endpoints= | endpoint=, id=, icon=}` declares a host. A declaration
problem never stops the file; the host is left out of the list instead. A declaration without `id` gets a
stable one made from its label, ignoring case. Source: nemo-choice for that id, which differs from the
reference's.

### HOSTS-DECL-002: Declarations that are left out
Verification: conformance
nemo drops a declaration, and warns about it naming its line, when a member is unknown, is of the wrong type,
or is missing (`endpoints` or `endpoint`); when its id is not a host ID; when its label or endpoints fail
the checks `hosts.put` makes (HOSTS-PUT-002); or when an earlier declaration, not removed, already has its
label, ignoring case. The warnings come in that order: member problems, then label and endpoint problems,
then labels taken, each in file order. Taken labels are worded as for `hosts.put` (HOSTS-PUT-002), naming the
label already in use. A removed declaration takes no label, so one that its label hid is listed instead.

### HOSTS-PUT-001: `hosts.put`
Verification: conformance
`hosts.put {host}` stores `host` exactly as sent, members in the order sent and unknown ones kept, except
that `source` is dropped, `id` is added when missing (`host:` and a new UUIDv7, after the other members),
and `updated_at` is set to the time of the put (in place when present, else last). A host with the id of a
stored one replaces it in place; with the id of a declared one, it is listed instead of the declaration; a
removed declaration comes back. It answers `{host, hash}`.

### HOSTS-PUT-002: What a host must be
Verification: conformance
Checked in this order, each failure `bad_request` with the reference's wording: `id`, when given, is
`host:` and a UUID; `label` is not empty, has no white space at either end and at most 64 characters;
`endpoints` has at least one; each endpoint is non-empty and, when it has a scheme, is `unix://` with an
absolute path, `ssh://` with a host, no password and a valid port, `http(s)://` with a host and no query or
fragment, or `npipe://` with a path only; `tailnet`, `tailnet-serve` and `login-server` are listen-only, and
other schemes are refused. A value with no scheme passes (a path or a label). A label another listed host
already has, ignoring case, is `conflict`: `the label "L" is already used by the host at ENDPOINT`, with
` declared at FILE:LINE` for a declared one.

### HOSTS-PUT-003: A put that changes nothing
Verification: conformance
A put of the stored host with the same id that differs from it only in `updated_at` stores nothing and
answers the stored host, with no event.

### HOSTS-PUT-004: Where hosts are kept, and how many
Verification: unit
A server without a state directory lists only declared hosts; `hosts.put` and `hosts.remove` (of a listed
host) fail with `not_supported`. A put that would make the stored file larger than 1 MiB fails with
`too_large`. A stored file that cannot be read makes every hosts call fail with `conflict`, naming the file.

### HOSTS-STORE-001: The stored file
Verification: unit
Stored hosts and removed declarations are kept in `hosts.json` in the state directory, so they outlive the
server. Source: nemo-choice for the file's place (the reference keeps an equivalent file elsewhere).

### HOSTS-REMOVE-001: `hosts.remove`
Verification: conformance
`hosts.remove {id}` takes the host out of the list and answers `{removed: true, hash}`. A stored host is
deleted; a declared one is hidden until a put with its id, and removing a stored host that replaced a
declared one hides the declaration too. An id that is not listed, or none, answers `removed: false` and
changes nothing. An id that is not `host:` and a UUID is `bad_request`.

### HOSTS-EVENT-001: `hosts_changed`
Verification: unit
Whenever the list's hash changes, by a put, a remove or a config reload, every connected client receives
`hosts_changed {hash}`. Source: nemo-choice. The reference's documentation describes this event; the
reference 1.0.1 was not seen to send it.

## `nemo hosts` and `-S LABEL`

### HOSTS-CLI-001: Your home server
Verification: conformance
`nemo hosts` and its subcommands work on the host list of your home server: the one `NEMO_HOME`, else
`REX_HOME`, names (an address), else this machine's own server, started when missing. `-S`, `NEMO_SERVER`
and `REX_SERVER` do not change which server that is. Source: nemo-choice where the reference also merges in
this machine's own list when the home is elsewhere, and holds changes for an unreachable home: nemo uses
the home's list alone, and a change fails when the home cannot be reached.

### HOSTS-CLI-002: Listing
Verification: conformance
`nemo hosts` (or `hosts list`) prints `No hosts. Add one with: nemo hosts add LABEL ENDPOINT` for an empty
list, else a table `LABEL ENDPOINTS SOURCE`, endpoints joined by `, ` and SOURCE being the declaring line or
`stored`; when the home is not this machine, a FROM column, after ENDPOINTS, names it (the socket's file
name, or USER@HOST). Declaration warnings go to standard error. `--json` prints `{home: {label, endpoint,
this_machine, reached}, hosts: [{host, from: "home", held: false}], warnings}`.

### HOSTS-CLI-003: Adding
Verification: conformance
`nemo hosts add LABEL ENDPOINT... [--icon NAME]` stores `{id, label, endpoints, icon?, added_from}`: a new
`host:` UUIDv7 and this machine's host name. A label already listed, ignoring case, fails with exit 1,
naming that host's endpoints and the `hosts edit` command that would change them. It prints `Added LABEL.`,
or `Added LABEL to HOME.` when the home is elsewhere.

### HOSTS-CLI-004: Changing and removing
Verification: conformance
`nemo hosts edit LABEL` takes `--label NEW`, `--endpoint E` (repeatable, replacing every endpoint) and
`--icon NAME` (empty removes it); with none of them it fails with exit 2. It stores the listed host with
those changes, every other member kept, and prints `Changed LABEL.` with the new label. `nemo hosts remove
LABEL` removes the host and prints `Removed LABEL.`. Labels are matched ignoring case; an unknown one fails
with exit 1: `no host has that label: "L"`.

### HOSTS-CLI-005: Checking
Verification: conformance
`nemo hosts check [LABEL...] [--json]` tries every host, or those named, all at once: each host's
endpoints in turn, each with up to `--timeout`. A host is `reachable` at the first endpoint whose server
answers; `down` when ssh reached its machine but found no server running there, or neither program
installed; otherwise `unreachable_from_here` (in the table, `not reachable from here`), including when
nemo cannot use the endpoint at all. The table is `LABEL STATUS ENDPOINT DETAIL`, sorted by label:
ENDPOINT is the one that answered, else the first tried (or the one that was down), and DETAIL says why
in a few words (`no socket at this path` for a missing socket). `--json` prints `{hosts: [{label, id,
status, detail?, endpoint?, attempts: [{endpoint, error?}]}]}` with the token as status and `endpoint`
only when one answered. It exits 0 even when no host answers.

### HOSTS-CLI-006: `-S LABEL`
Verification: conformance
A value of `-S`, `NEMO_SERVER` or `REX_SERVER` that is neither a path (starting with `/` or `.`) nor has a
scheme is a host's label, matched ignoring case in the home's list (HOSTS-CLI-001). The client tries its
endpoints in turn and uses the first that answers. When none does, it fails with exit 4: `host "L" could
not be reached:` and a line for each endpoint. An unknown label fails with exit 4 too. Source: nemo-choice
for that one (the reference takes an unknown name for a machine to reach over HTTPS, a transport nemo
lacks).

## `nemo terminfo host`

### TI-HOST-001: Installing the entry on another machine
Verification: conformance
`nemo terminfo host install DESTINATION [-- SSH_OPTIONS...]` takes exactly one destination
(`[ssh://][USER@]HOST[:PORT]`; otherwise exit 2) and runs `ssh -T -o ControlMaster=no -o ControlPath=none
SSH_OPTIONS -- DESTINATION COMMAND` with `TERM=xterm-256color`, the entry's source on standard input.
COMMAND makes `~/.terminfo` and compiles the source there with `tic -x`, printing a marker when that
succeeds. ssh's own output goes to standard error. A failed ssh fails the command (exit 1) with
`ssh DESTINATION: exit status N`, and so does a run without the marker. HOST must pass the check of
TI-HOST-003. On success the command prints `installed xterm-rex on HOST`.

### TI-HOST-002: Recording it
Verification: conformance
After installing, HOST is added to `terminfo-hosts` (TI-GUARD-002) unless listed already, ignoring case,
and so is the `hostname` that `ssh -G SSH_OPTIONS -- DESTINATION` resolves, when it differs: each gets
`recorded H in FILE` or `H was already recorded in FILE`. Further lines say that other names for the
machine are not covered and, when there is no guard file, that the list needs one. Last, `ssh -G` run
with `TERM=xterm-rex` decides between `verified: ssh sends TERM=xterm-rex to DESTINATION` and
`ssh still sends TERM=xterm-256color to DESTINATION` (a `SetEnv TERM` read earlier wins); either
way the command succeeds. The file is rewritten whole with mode 0600; when the guard file exists, it is
rewritten too, so that its `Match` line lists the hosts.

### TI-HOST-003: Listing and forgetting
Verification: conformance
`nemo terminfo host ls` prints each line of the file that is neither blank nor a comment, in order, or
`no hosts are recorded in FILE`; `--json` prints `{file, hosts}` (`hosts` is `null` when none).
`nemo terminfo host forget HOST` takes HOST's lines out, ignoring case, keeping every other line, and
prints `forgot HOST`, or `HOST was not recorded in FILE` (still exit 0). A host name may use only
letters, digits, `.`, `-`, `_` and `:`; another fails with exit 1, naming the first character that
is not allowed. The guard follows the file as in TI-HOST-002.

## `nemo server install` and `uninstall`

### SRV-INSTALL-001: A systemd user service
Verification: unit
`nemo server install [--user] [--json] [-- SERVER-FLAG...]` needs `systemctl` and a user manager that
answers `systemctl --user show-environment`; without them it fails (exit 1), suggesting `nemo server start`.
It writes `$XDG_CONFIG_HOME/systemd/user/nemo.service` (else `~/.config/…`), which starts with a line saying
nemo wrote it and a line recording the server flags, runs this nemo's absolute path with `server run` and
those flags, restarts it on failure and is wanted by `default.target`. A unit there that nemo did not write
is left alone (exit 1). Without `--`, the recorded flags are kept; `--` alone drops them. It then runs
`daemon-reload` and `enable --now`, or only `enable` when a server already answers (saying when that one
keeps old settings), and, without `--user`, `loginctl enable-linger`, whose failure is only a note. It
succeeds once this machine's server answers, within 10 seconds, printing what it did and
`Server installed and running.`; `--json` prints `{unit, unit_status, flags, at_boot, linger, running,
notes?}`. Source: nemo-choice (DEV-062).

### SRV-INSTALL-002: Over ssh
Verification: conformance
`nemo server install [--user] [--json] [--yes] [--label LABEL] [--binary FILE] ssh://[USER@]HOST[:PORT]
[-- SERVER-FLAG...]` first runs a script on the machine that reports its `uname -s`, `uname -m`,
`systemctl` and nemo. A machine that is not Linux, or has no `systemctl`, is refused before anything
changes. The build copied is FILE, else this nemo when it is built for `linux/` and the machine's
architecture; otherwise the command fails with exit 2, saying how to build one. It is staged on the target and the temporary program must
run and report the expected version, commit and API revision (the build time aside)
before it replaces `~/.local/bin/nemo`. A missing loader or an incompatible build
leaves the previous file in place. Then that nemo runs `server install` with
`--user`, `--json` and the flags after `--` passed on. Every ssh command is printed to standard error as
`+ ssh [USER@]HOST COMMAND` (with `< FILE` for the copy); the copy and the install then ask `Run it? [y/N]`
and stop on anything but yes (exit 1, `stopped; nothing more was changed on …`), unless `--yes`. All ssh
runs use `-T`, `BatchMode=yes`, no forwarding and keepalives. `--label`, `--binary` and `--yes` without an
address fail with exit 2. Source: nemo-choice (DEV-062).

### SRV-INSTALL-003: The machine joins your hosts
Verification: conformance
After a remote install the machine is added to your home's hosts (HOSTS-CLI-001) under LABEL, or under its host
name when no LABEL is given, with the address as given; a host of that label with that address already is left as it is, and
one with other addresses is left alone with a note naming the `hosts edit` command. An unreachable home is
a note, not a failure. The command ends with `nemo server is installed on [USER@]HOST; reach it with: nemo -S
LABEL ls`.

### SRV-INSTALL-004: Uninstalling
Verification: conformance
`nemo server uninstall [--user] [--json] [ssh://…] [--yes]` runs `systemctl --user disable --now
nemo.service`, deletes the unit and reloads, saying lingering stays on; with no unit there is nothing to
do (exit 0), and a unit nemo did not write is left alone (exit 1). Over ssh it runs the machine's nemo
(`~/.local/bin/nemo`, else the one on its `PATH`) with `server uninstall`, after asking as in
SRV-INSTALL-002; the copied nemo and the host entry stay.
