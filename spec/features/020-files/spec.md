# 020: copying files

Status: implemented; the terminal's own file methods are DEV-026, for the native apps. Source:
rex-observed (Rex 1.0.1 behind `sockproxy`, with `rex cp` in each direction and
`session.new_block`/`block.method` called directly) unless stated.

A session can hold fs blocks: handles on the server's files with no terminal. `nemo cp` makes one, asks it to
send or receive a tree of files, moves the bytes over a data connection as a tar stream, and closes it.

A session can also hold tunnel blocks, which carry TCP connections and Unix socket connections between the
server's machine and a client: a dial tunnel opens a connection on the server's side for every stream its
owner starts, and a listen tunnel accepts connections on the server's side and has its owner carry each one.

## fs blocks

### FS-BLOCK-001: Making one
Verification: conformance
`session.new_block` with flavor `com.superlogical.fs.fs` makes a detached block (creator
`com.superlogical.fs`, label `fs` unless given) owned by the caller. Its one option, `working_dir`, is an
absolute path or starts with `~` (the server's home directory; absent, null or empty means `~`); other
options are ignored. A layout places one the same way (TREE-FLAVOR-001). A bad one fails with `bad_request`, the message `creating "com.superlogical.fs.fs":
working_dir: ` and then `"D" is not an absolute path and does not start with ~`, the error of looking it up
(`stat D: no such file or directory`), or `D is not a directory`.

### FS-BLOCK-002: Not kept
Verification: unit
fs blocks are left out of saved sessions, so none comes back after a restart; one that was in a window
leaves its split to the other side, and a window that held only fs blocks is not restored. `block.method` on one offers
only the methods below; any other is `method_not_found` `method not found: "M"`.

### FS-UP-001: upload_begin
Verification: conformance
`upload_begin {ref, path?, roots, entries, size}` prepares a tree to arrive. `ref` is `upload:` and a UUID in
canonical form (`ref "R" does not start with "upload:"`, `ref "R" does not end with a UUID in canonical
form`). roots, entries and size must describe a tar with something in it: at least one root, no fewer
entries than roots, a size of zero or more (else `roots R, entries E and size S do not describe a tar with
something in it`). `path` is relative to the block's directory unless absolute, `~` being the home
directory; empty is the block's directory. When it is a directory the roots go inside it. Otherwise it
must name nothing or a file, in a directory that exists (else `not_found` `not found: stat P: …`), must not
end with `/` (`P: is not a directory`), and roots must be 1 (`P: is not a directory, and N sources cannot
share one name`); the root then takes its name. The answer is `{ticket, expires_in_ms, path}`, path being
the absolute destination. Messages name absolute paths; refusals are `bad_request` unless said otherwise.

### FS-UP-002: Receiving the tree
Verification: unit
The tree arrives as a tar whose entries are directories, regular files and symbolic links, with clean
relative names, each under one of `roots` top-level names and after its directory; a root may not be a
link. It is unpacked beside the destination first. Unless it has exactly the announced roots, entries and
bytes, nothing more happens. Next, an incoming file at the place of an existing directory, or an incoming
directory at the place of an existing file, anywhere in the tree, stops it. Only then does it move into
place: incoming files take the place of existing ones, and incoming directories merge into existing ones,
keeping what was not sent. Modes and modification times come from the tar; owners do not. On any
refusal the destination is as it was and the staging is removed.

### FS-DOWN-001: download_begin
Verification: conformance
`download_begin {ref, paths, recursive?}` prepares a tree to send. `ref` is `download:` and a UUID, checked
as above; `paths` may not be null or empty (`paths is empty`). Each path is resolved as in FS-UP-001; one
holding `*`, `?` or `[` is a pattern the server expands, and one that matches nothing is `not_found` `not
found: P matches nothing`. Each root must exist (`not_found` `not found: stat P: …`), be a directory only
with `recursive` (`P: is a directory; copying one needs recursion`), and otherwise be a regular file (`P:
is not a file or a directory, so it cannot be copied`); a root that is a link is followed. The answer is
`{ticket, expires_in_ms, roots, entries, size}`: entries counts every directory, file and link that will
be sent, size the bytes of the files. Inside a directory links are sent as links, and devices, FIFOs and
sockets are left out.

### FS-DATA-001: The bytes connection
Verification: conformance
A transfer's ticket opens `/api/data` with subprotocol `rex.data.bytes.v1`, with the hello and accept of
DATA-HS-001/002; another subprotocol is refused. After that each side sends binary messages that, joined,
are its stream, and ends it with an empty message: on an upload the server's stream is empty and the
client's is the tar; on a download the reverse. The tar is POSIX (PAX) with each root's base name as
its top level, a PAX `mtime`, uid and gid 0 and no owner names. Once the tar is in place the server
closes with 1000; a refused upload closes with 4006, `data stream broke a rule`, and the server logs
why.

## `nemo cp`

### CP-ARGS-001: Which side is which
Verification: conformance
`nemo cp [-r] [--progress] [-s SESSION] SOURCE... DEST`. A path starting with `:` is on the server (-S, else
the default); one starting with `LABEL:`, where LABEL is a host of your home's list (HOSTS-CLI-001, any
case) and has no `/` before the colon, is on that host, and naming a server as well (`-S`, `NEMO_SERVER`)
is then a usage error. Every source or else the destination is on the server, and all of them on one
server; otherwise exit 2.

### CP-ARGS-002: Checks before connecting
Verification: conformance
A local source that is a directory needs `-r` (`S: is a directory; copying one needs recursion`); one that is
neither a file nor a directory is refused (`S: is not a file or a directory, so it cannot be copied`), both
with exit 2. A local destination ending in `/`, or `.`, must be a directory (`D: is not a directory`, exit
2); another must be a directory or sit in one.

### CP-BLOCK-001: The copy's block
Verification: conformance
The copy runs in an fs block (`working_dir` `~`, label `nemo cp`) made with `session.new_block` in the session
`-s` names, else the one the server picks (CLI-CTX-001), else the first `session.list` gives; with no
session at all it fails with exit 3, saying to create one. The client attaches to the session first and
closes the block when done, whatever happened.

### CP-UP-001: Uploading
Verification: conformance
The client counts its sources as FS-DOWN-001 counts, calls `upload_begin` with the destination as typed,
and sends the tar (FS-DATA-001). Close 1000 is success; 4006 fails (exit 1) saying the server refused the
upload and that nothing was changed.

### CP-DOWN-001: Downloading
Verification: conformance
The client calls `download_begin` with the server paths as typed and `recursive` for `-r`, then receives the
tar and places it as FS-UP-002 does: into DEST when it is a directory, else, for a single root, as DEST
(several roots are refused: `D: is not a directory, and N sources cannot share one name`). `--progress`
prints `N of M bytes (P%)` on standard error as it goes.

## Tunnel blocks

### FWD-BLOCK-001: Making one
Verification: conformance
`session.new_block` with flavor `com.superlogical.tunnel.dial` or `com.superlogical.tunnel.listen` makes a
detached block of creator `com.superlogical.tunnel`, labelled `dial` or `listen` unless the request gives a
label, owned by the client that made it. A layout places them the same way (TREE-FLAVOR-001).

### FWD-BLOCK-002: Options
Verification: conformance
Options are decoded strictly. A field nobody knows fails with `internal` and the message `creating "F":
decoding flavor options: json: unknown field "X"`; a value whose type does not fit, such as a port outside 0..65535,
with `bad_request` and Go's decoding message, naming the field as `DialOptions.port` or `ListenOptions.port`.
Every other refusal below is `bad_request` with the message `creating "F": ` and then the text given.

A dial tunnel takes `host` and `port`, or `path`, and an optional `client_address`, which it only reports.
Both kinds of target at once is `give either path or host and port, not both`; neither, or an empty host, is
`streamrelay: dialer needs a host or a path`; a host with port 0 or none is `streamrelay: dialer needs a port`.

A listen tunnel takes `address` (an IP address, 127.0.0.1 by default) and `port` (0 picks one), or `path`, or
`ssh_agent`, and an optional `client_target`, which it only reports. `path` with an address or a port is
`give either path or address and port, not both`; `ssh_agent` with any of them is `ssh_agent chooses where
the tunnel listens, so give no path, address or port`. An address that is not an IP address alone is
`listen address: ` and the error of Go's `netip.ParseAddr`, and an address it cannot listen on is
`streamrelay: ` and the error of listening, such as `listen tcp A:0: bind: can't assign requested address`.

`client_address` and `client_target` may hold up to 255 bytes (`client_address is N bytes, longer than 255`).

### FWD-BLOCK-003: Unix sockets
Verification: conformance
A `path` is absolute, or is `~` or starts with `~/` for the server's home directory (else `path: "P" is not
an absolute path and does not start with ~/`). A listen tunnel makes the directories its socket needs (mode
0700) and gives the socket mode 0600. If the path already names something: a socket nothing answers on is
replaced; one that answers fails with `conflict` and `conflict: streamrelay: listen unix P: bind: address
already in use`; anything else with `streamrelay: the path exists and is not a socket: P`. The socket goes
away with its block. A dial tunnel's socket need not exist until a stream opens.

### FWD-BLOCK-004: Kept across restarts
Verification: unit
Tunnel blocks are saved with their options as given. A restarted server makes them again, without an owner,
and its listen tunnels listen again on the same address and port or socket; one that asked for port 0 gets
a new port. A tunnel that cannot be made again, for example because its port is taken, is left out, and the
server logs why.

### FWD-INFO-001: info
Verification: conformance
`block.method info` (arguments ignored) answers `flavor` (`dial` or `listen`); for a dial tunnel `target`,
`host:port` or the socket's absolute path; for a listen tunnel `address`, the address and port it listens on
(the chosen port for port 0, IPv6 in brackets) or the socket's absolute path; `requested_path`, the `path`
option as given, when there is one; `ssh_agent: true` for an agent tunnel; `client_address` or
`client_target` when given; `last_owner`, the ID of the client that owned the block most recently, which
stays after that client loses it and is absent when no client has owned it since the block was made or
restored; and `connections`, the number of streams it carries now. Other methods are `method_not_found`.

### FWD-LISTEN-001: Accepting
Verification: conformance
For each connection a listen tunnel accepts, the server emits block event `connection_requested` with `ref`
(`conn:` and 26 characters of base 32), `peer` (the remote address and port, empty for a Unix socket) and
`client`, the owner's ID. A connection nobody takes within 60 seconds is closed. A listen tunnel with no
owner keeps listening and closes each connection as soon as it is accepted.

### FWD-DATA-001: Streams
Verification: conformance
`data.connect` grants a ticket for a tunnel block whatever the ref; the stream is judged when it opens,
after ACCEPT. Unless its subprotocol is `rex.data.bytes.v1` and its ref is `conn:` and something more, it
closes with 1008 `data provider unavailable`. A client other than the block's owner gets 4006 `data stream
broke a rule`. A dial tunnel then connects to its target; if that fails the stream closes with 1001 `data
provider canceled` and the server logs why. A listen tunnel hands over the connection its ref names; an
unknown ref closes with 1008 `data provider unavailable`. After that, bytes flow both ways as binary
messages; an empty message from the client ends the connection's writing side, and the connection's end of
file is sent as an empty message. Once both directions have ended, the stream closes with 1000. A client
that goes away resets the connection; a connection that fails closes the stream with 1001, and closing
the block closes its streams with 4000 `block closed`.

### FWD-AGENT-001: Every terminal's own agent socket
Verification: conformance
A server started by `nemo server run` keeps links under `RUNTIME/agent/H/`, where RUNTIME is its runtime
directory and H the first 8 hex digits of the SHA-256 of its endpoint URL. It makes the directory with mode
0700 when it starts (refusing a link or another account's directory there), clearing links an earlier run
left, and removes it when it stops. When the server
was started with `SSH_AUTH_SOCK`, its own agent, read once at start, the file `ambient` holds that path and each session has a
link `s-ID12` (the last 12 characters of its ID) to it; without one there is no `ambient` and a session has
an `s-` link only while an agent tunnel holds it. Each terminal has a link `t-ID12` to its session's
`s-` link, and the program's `SSH_AUTH_SOCK` is that link, unless the client gave the terminal an
`SSH_AUTH_SOCK` of its own. A terminal's link goes when its block closes, and a session's when it is
destroyed.

### FWD-AGENT-002: Agent tunnels
Verification: conformance
A listen tunnel with `ssh_agent` listens on the socket `f-ID12` of its session in that directory and points
the session's `s-` link at it, so every terminal of the session, those already running included, reaches
the tunnel's agent. When the tunnel closes the link points back to the server's agent, or goes when the
server has none. A session holds one
agent tunnel: a second fails as the socket's path is in use (FWD-BLOCK-003). A restarted server makes the
agent tunnel and the links again.

### FWD-AGENT-003: Moving terminals
Verification: conformance
A window moved to another session with `session.transfer_window` takes its terminals to that session's
agent: their `t-` links point at its `s-` link.

## `nemo forward`

### FWD-CLI-SPEC-001: Writing a forward
Verification: conformance
`-L` and `-R` take `[bind_address:]port:host:hostport`, `[bind_address:]port:socket`, `socket:host:hostport` or
`socket:socket`, split at colons outside brackets; any part containing a slash is a socket's path. Any other
shape is `forward "S": want [bind_address:]port:host:hostport, [bind_address:]port:socket,
socket:host:hostport or socket:socket`. The bind address is an IP address (IPv6 in brackets),
`localhost` (127.0.0.1) or `*` (every interface, the same as 0.0.0.0), 127.0.0.1 when left out (else `bind address "B" is not an IP
address, localhost or *`); the listening port is 0 to 65535 (`listen port: "P" is not a number from 0 to
65535`) and the far port 1 to 65535 (`host port: "P" is not a number from 1 to 65535`). The socket on the
server's side has to be absolute or begin with `~/` (`the socket "P" is on the server, so its path has to
be absolute or begin with ~/`; the reference's message words the condition a little differently) and is
cleaned but keeps its `~/`; the one on this side may be relative and is
made absolute, `~/` being this machine's home. Each message starts with `forward "S": `. With no `-L` or
`-R`, the command fails with `give at least one -L or -R`. All of these exit with 2 before connecting.

### FWD-CLI-NEW-001: Running forwards
Verification: conformance
`nemo forward new [-s SESSION] (-L|-R) SPEC...` attaches to the session `-s` names, else the default one.
For `-L` it listens here first (a socket as FWD-BLOCK-003 says; failing, exit 1 with `listening for -L ...:
streamrelay: ` and why), then makes a dial tunnel with the far end and `client_address`, where it listens.
For `-R` it makes a listen tunnel with the near end and `client_target`, where it connects. Each label is
`fwd ` and the forward in normal form (`-L 127.0.0.1:0:host:5432`, bind addresses as `127.0.0.1`, `[::1]` or
`0.0.0.0`, IPv6 hosts in brackets). Each connection accepted here becomes a stream with a fresh `conn:` ref; each
`connection_requested` naming this client becomes a stream, then a connection made here. It prints
nothing unless `-v`, which logs as `DATE TIME LEVEL message key=value...`; warnings always show, among them
one per orphaned tunnel of the session. It runs until interrupted (SIGINT or SIGTERM), when it closes its
blocks and exits 0, or until no forward of its is left, exiting 0 (a closed block stops its forward, with a
warning), or until the session is destroyed, exiting 3 with `session …ID is gone, so its forwards stopped`.

### FWD-CLI-NEW-002: Taking over
Verification: conformance
Before making a block, a forward whose listening end is not port 0 looks for a tunnel block of the same
flavor and label that nothing carries: orphaned, or away with a last owner whose client has this machine's
label (the short host name, which the CLI sends as its client label). It takes such a block with
`session.own_block` mode `take`, and logs that it adopted it.

### FWD-CLI-NEW-003: Reconnecting
Verification: unit
When its connection drops, `forward new` resets the connections it was carrying and connects again, first
after half a second, then waiting twice as long each time, up to ten seconds, offering its reconnect
token. If the server gives back the same client, the forwards go on. Otherwise it attaches again, stops
the forwards whose blocks are gone, and takes back the rest; a session that is gone ends the run as in
FWD-CLI-NEW-001. Checked by hand against Rex and nemo servers restarted under a running forward, and by a
test that cuts a running forward's connections through a proxy socket.

### FWD-CLI-OPEN-001: Open's targets
Verification: conformance
`nemo forward open [-b BIND] [-p PORT] [-s SESSION] [--url-only] TARGET` and `nemo forward share` with the
same flags but `--url-only` read TARGET thus. One beginning `block:` is a block's ID. One holding `://` is a
URL (an error parsing it is `target "T": ` and the parser's message); its host is `localhost` when empty,
and without a port it takes its scheme's usual one: 80 for http, 443 for https, 22 for ssh, 5432 for
postgres and postgresql, 3306 for mysql, 6379 for redis and 5900 for vnc, else the usage error `target "T":
give a port; nemo does not know the usual port for S`. One holding a colon is host:port, which needs a host
(`target "T": want a URL, host:port or port`); a port outside 1 to 65535 is `target "T": port "P" is not a
number from 1 to 65535`. Digits alone making a number from 1 to 65535 are a port on `localhost`. Anything
else names a terminal block for open (FWD-CLI-OPEN-002) and is `target "T": want a URL, host:port or port`
for share; an empty one is `target must not be empty` for open. `--bind` takes what a bind address in
FWD-CLI-SPEC-001 takes (else `--bind: bind address "B" is not ...`), `--port` 0 to 65535; both default to
127.0.0.1 and 0. Open makes the -L forward `BIND:PORT:host:port`, share the -R one, and both then run as
FWD-CLI-NEW-001 says.

### FWD-CLI-OPEN-002: Opening a terminal's port
Verification: conformance
For a block target, open resolves it in the session `--session` names (any session for a full ID), attaches
to the block's session, and refuses a block that is not a terminal with `block "T" is FLAVOR, not a terminal,
so it has no ports to forward`. It calls the terminal's `ports` method; of the TCP ports there, with
0.0.0.0 taken as 127.0.0.1 and `::` as `::1`, none is `no program in block "T" is listening on a TCP port`,
and several are listed, one `  nemo forward open ADDRESS:PORT  (PROGRAM)` line each, after `the programs in
block "T" listen on N ports; forward one with:`, where PROGRAM is the base name of the process's script,
else its argv0; both exit 1 and forward nothing. One port is forwarded as an http target, and the tunnel
block goes in the terminal's session.

### FWD-CLI-OPEN-003: Showing and opening the URL
Verification: conformance
Once the forward listens, open prints on standard output the target's URL (`http://` and host:port for a
target that is not one) with its host and port replaced by where the forward listens; the host is
`localhost` for 127.0.0.1 and for a wildcard address. Unless `--url-only` is given it then opens that URL:
for http and https, it tries each colon-separated command of `$BROWSER` in turn, skipping those that are not
installed, splitting each at spaces and putting the URL in place of every `%s`, or after the arguments when
there is none; the first one that runs decides. Otherwise the system's handler opens it (`open` on macOS,
`xdg-open` elsewhere). A failure is the warning `warning: could not open URL: ` and why, and the forward
goes on.

### FWD-CLI-SHARE-001: Showing a shared port
Verification: conformance
Once the server listens, share prints on standard output where: the target's URL with host and port
replaced, or host:port for a target that is not a URL. The host is `localhost` for 127.0.0.1; for a wildcard
address it is the host of the server's `ssh://` address, or `localhost` for a server reached by a socket.

### FWD-CLI-AGENT-001: Lending an agent
Verification: conformance
`nemo forward ssh-agent [-s SESSION] [--agent PATH]` runs one `-R` forward from the session's agent tunnel
to the agent socket here: PATH, or else `SSH_AUTH_SOCK`, made absolute against the working directory and
not checked until a connection uses it. With neither it is the usage error `no SSH agent to forward:
SSH_AUTH_SOCK is not set; start an agent or give --agent`. The forward is written `-R ssh-agent:PATH`, its
block labelled `fwd -R ssh-agent:PATH` with options `ssh_agent` and `client_target` PATH; otherwise it runs
as FWD-CLI-NEW-001..003 say.

### FWD-CLI-AGENT-002: Replacing an agent forward
Verification: conformance
Before making its block, the command takes over any agent tunnel of the session that FWD-CLI-NEW-002 would
let it take, whatever agent the tunnel carried and keeping its label. Failing that, it closes the session's
agent tunnel, if any, and warns `replaced the SSH agent forward the session already had` with `block`,
`client` (the label of the client carrying it) and `state` as FWD-CLI-LS-001 gives it. The run that carried
the closed tunnel stops as for any forward whose block was closed.

### FWD-CLI-LS-001: Listing
Verification: conformance
`nemo forward ls [-s SESSION | -A] [--json | -q] [--short=false]` lists the tunnel blocks of the session,
or of every session when `-A` is given or none is picked out and there are several (with a SESSION column
first, as CLI-LS-003 says), with STATE, ID, DIRECTION, CLIENT, LISTEN, CONNECT and CONNS. STATE is `active`
when the block's owner is connected, `away` when its last owner is a lost client, else `orphaned`.
DIRECTION is `client -> server` for a dial tunnel and `server -> client` for a listen tunnel; LISTEN and
CONNECT are `client_address` and `target` for the first, `address` and `client_target` for the second, `-`
when empty; CLIENT is the client's label. `--json` prints `{"forwards":[...]}` with `session_id`,
`block_id`, `state`, `direction` (`local` or `remote`), `client` and `client_label` when known, `listen`
and `connect` when known, and `connections`; `-q` prints full IDs. After the list, standard error warns of
orphans: `warning: N forwards have no client; close them with nemo forward close --orphaned` (`1 forward
has ... close it`), or per session `... in session LABEL ... --orphaned -s LABEL` when the list has a
SESSION column.

### FWD-CLI-CLOSE-001: Closing
Verification: conformance
`nemo forward close [-s SESSION] FORWARD...` closes the forwards named by ID in the session; `--orphaned`
closes its orphaned ones and `--all` every one. Neither IDs nor a flag, or both, is the usage error `give
forwards to close, or --orphaned or --all`; an ID that names no block fails as a target (exit 3).
