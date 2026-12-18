# 020: copying files

Status: in progress. Source: rex-observed (Rex 1.0.1 behind `sockproxy`, with `rex cp` in each direction and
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
options are ignored. A bad one fails with `bad_request`, the message `creating "com.superlogical.fs.fs":
working_dir: ` and then `"D" is not an absolute path and does not start with ~`, the error of looking it up
(`stat D: no such file or directory`), or `D is not a directory`. A layout cannot hold an fs block
(`not_supported`, DEV-052).

### FS-BLOCK-002: Not kept
Verification: unit
fs blocks are left out of saved sessions, so none comes back after a restart. `block.method` on one offers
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
label, owned by the client that made it. Tunnel blocks are made only this way: in a layout they are
`not_supported` (DEV-052).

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
