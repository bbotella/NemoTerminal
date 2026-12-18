# 019: remote hosts over SSH

Status: in progress. Source: rex-observed (Rex 1.0.1, run against a private `sshd` on 127.0.0.1 whose
sessions get an empty environment, with an `ssh` wrapper on `PATH` that logs each command line) unless
stated.

A client reaches a server on another machine with an `ssh://` address. Nothing new listens on the network:
the system's own `ssh` logs in with the user's keys, agent and configuration, finds or starts the far
server, and forwards a local Unix socket to the far one. Everything after that is the ordinary protocol.

Left for later in this feature: the host list (`hosts.*`, `rex.host`, `nemo hosts`, `-S LABEL`; DEV-057),
running a block on another host (`-H`), `terminfo host` (DEV-025) and `server install ssh://`.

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

### SSH-FIND-001: One ssh run finds or starts it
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

## The forward

### SSH-FWD-001: A local socket leads to the far one
Verification: conformance
The client runs `ssh -N` forwarding a new socket in `ssh/` under the runtime directory (mode 0600) to the
far socket, with no control master and keep-alives every 15 s, waits until the local socket accepts, and
then speaks the protocol through it. The control connection and every data connection of that client go
through the same forward, which ends when the control connection does. ssh asks nothing on the terminal:
it runs in batch mode, in a session of its own.

## Errors

### SSH-ERR-001: What goes wrong, said plainly
Verification: conformance
Every failure of the ssh transport exits 4 and begins `connecting to ssh://…:`, followed by one of: ssh
could not connect to the host (with ssh's last line of error); neither nemo nor rex was found there;
no server is running there and none was started (autostart off, with the far side's error); the far server
did not say where it listens; or no server answered through the forward. Messages are nemo's own.
