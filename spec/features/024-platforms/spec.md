# Remote access, macOS audio and Windows

The reference is the personal server at revision 77. This increment extends
feature 023. Its wire schema is in `spec/api`. It includes a Windows server
and command-line client. The graphical clients have separate roadmaps.

## Windows

### WIN-PIPE-001 — Local endpoint

The personal server MUST listen on a local named pipe scoped to the current
Windows account SID. A runtime directory override MUST distinguish independent
servers of the same account. The pipe MUST reject network clients, grant access
only to its owner and the operating system, and fail if it is already in use.
The CLI MUST accept `npipe:////./pipe/NAME` and use the same local transport for
control, data and local network requests. A named pipe on a different host
MUST be rejected. A client MUST let a local server identify the caller
without allowing impersonation or delegation. The wire identity MUST be
`windows_peer` over `named_pipe` with a SID and the local pipe client PID.
It MUST NOT carry synthetic Unix user or group identifiers.

### WIN-PTY-001 — Terminal

Each terminal MUST use a Windows pseudoconsole with a bounded nonzero grid.
Programs MUST receive the requested arguments, working directory and environment
and produce VT output. Closing input, resizing, process exit and simultaneous
shutdown MUST release pipes, console and child handles without waiting forever
for an application to read or write. Closing a pane MUST terminate the process
tree associated with that pane.

### WIN-SHELL-001 — Shell and state

The default Windows shell MUST be a Windows executable. Direct launches,
PowerShell and command-shell invocations MUST preserve argument boundaries and
recognize Windows executable extensions. The server MUST recognize Windows
paths, preserve Unicode in state and reload saved sessions. A path containing
a drive letter MUST NOT be interpreted as a host specifier. Environment names
on Windows MUST be treated case-insensitively. A Windows server MUST accept both
drive-qualified paths and file URL style paths such as `:/D:/data` for
transfers. A single leading slash or backslash MUST be relative to the
root of the volume containing the home directory.

### WIN-OPS-001 — Personal server lifecycle

The CLI MUST support foreground operation, background startup, status, logs,
shutdown and launch at user sign-in. Registration MUST preserve existing
arguments on updates unless the caller supplies replacements, and removal
MUST be scoped to this account. Boot services MUST run for a designated user,
never under a default machine account. The CLI MUST keep service credentials
out of arguments, logs, settings and the registry it manages. Background child
processes MUST NOT pop up console windows. Both startup modes MUST validate network
options before saving them, without attempting enrollment or reading a key.

### WIN-SSH-001 — SSH with Windows

On Windows or when the remote endpoint is a Windows named pipe, the client
MUST use an independent noninteractive system SSH channel for control and
each data connection. Closing the control connection MUST close all its
channels. The SSH command MUST keep the user's host verification settings
and disable agent and port forwarding. A Windows client MUST reject an
explicit Unix socket path. The default local server MUST be reachable
without creating a network listener or forwarding a pipe name.

Discovery MUST support a Windows command shell without `sh`. A compatible
CLI on the remote PATH MUST implement `__internal autostart-status` and
`__internal dial-stdio`. The former reports local status as JSON. The latter
carries only protocol bytes over standard input and output. Both MUST use
the account's local endpoint and respect disabled autostart. The client
MUST select the remote command from fixed programs. The server response
MUST NOT supply executable names, shell commands or arguments.

### WIN-POLICY-001 — Administrative configuration

The Windows server MUST read administrative policy from the machine registry
and the machine configuration directory, merge restrictions and deny remote
features on unreadable or invalid managed configuration. Unsupported platform
operations MUST return a clear diagnostic without writing Unix configuration.

### WIN-PLUGIN-001 — Process blocks

Windows process plugins MUST receive their own control pipes. Named pipe data
channels MUST use the same per-account access controls as the terminal server.
Helper launch and termination MUST release inherited handles on every path.

## Common transport rules

### NET-LOCAL-001 — Admission

The server MUST route a remote connection only after its transport has
established the caller's identity. Trust MUST come from the transport, never
from an HTTP header, a client-supplied forwarding label or a display name.
Local-only methods and network management MUST be denied to remote clients.
Remote status MUST omit pairing details and private login material. A
reconnect or a data ticket MUST NOT transfer authority to another identity.
Removing a device, changing policy or stopping a listener MUST close its
established channels and prevent new ones without ending local sessions.

### NET-PROCESS-001 — Helpers

Built-in transports MUST start only on request, on explicit startup settings
or to restore a previously approved pairing. The server MUST use trusted
local helper paths, a private data endpoint and single-use stream tokens.
Unexpected helper exit, duplicate responses and late events MUST NOT revive
an obsolete transport or leak pending streams. Authentication material MUST
stay out of diagnostic messages, snapshots and process arguments.

### NET-TAIL-001 — Tailscale lifecycle

The local API MUST implement enable, disable, login, logout and rename for
a dedicated Tailscale node. The server MUST distinguish stored identities by
control URL, validate names and tags, accept an auth key through a file or
stdin and keep a previous login across disable. Logout MUST forget the login
only on success. A repeated enable MUST update the live access policy. The
CLI MUST support `server tailscale` operations, initial server flags, JSON
and a scannable address once HTTPS is ready. State changes MUST reach clients
subscribed to server events.

### NET-TAIL-002 — Tailscale connections

HTTPS MUST be served through the tailnet with a verified certificate and
Tailscale's authenticated peer identity. The default policy MUST restrict
access to the node owner. Tagged nodes require explicit membership opt-in.
A server MAY dial through this node only with outbound access enabled.
The node MUST respect device policy, including policy changes after startup.
The release build MUST exclude Tailscale diagnostic and flow log upload.

### NET-PAIR-001 — Local pairing window

Only the local owner MAY open a single five-minute window, confirm or reject
a pending request, close the window or remove a device. Each new invitation
MUST replace the old one. A guest with the current invitation MAY request
approval. Both endpoints MUST show the same six digits. Only explicit
approval of the pending identity MUST grant access. Rejection MUST leave
the window available to other devices. Expiry or closure MUST invalidate
the outstanding invitation. Confirmation MUST persist the device before
granting access and consume the invitation. Removal MUST disconnect the
device. Private invitation material MUST NOT be persisted or logged.

### NET-PAIR-002 — Connecting devices

The CLI MUST print an invitation or a QR code, support noninteractive use,
list, confirm, reject, close and remove, and save a peer only after approval.
A `pair://` host reference MUST contain an opaque identifier. Device keys
and transport addresses MUST use private local storage separate from host
metadata. A paired device MUST be able to reach control and data channels
after a restart. Another user or an unpaired device MUST NOT get access.
The transport MAY use an independently installed compatible helper for the
vendor's address format. Native links MUST be usable between Nemo installations
without installing Rex. The server MUST preserve the transport format
when restoring existing approvals. A local operator MAY select the native
provider or name an installed `rex-net-pair` executable with `--pair-helper`.
Only a trusted absolute local executable MAY be selected. A missing helper
for a saved format MUST produce a diagnostic and leave approvals intact.

As a `nemo-extension` the local CLI starts and finishes enrollment over
`nemo.pair.join` and `nemo.pair.complete` on the same connection. Closing
that connection MUST abandon unfinished enrollment. The CLI MUST store
only the approved server's reference in the ordinary host registry.
Invitations MUST also be accepted from stdin to avoid shell history.
The server MAY use an explicitly configured private relay list.

### NET-PAIR-003 — Guests

Direct access for a guest MUST be confined to data for the corresponding
forwarded client, block and authenticated issuer. A guest MUST NOT open
a control session. Duplicate admission MUST preserve the correct identity
binding and end old streams if the client changes. An idle guest MUST expire
after five minutes. The relay path from feature 023 remains available.

### NET-TAIL-003 — Host daemon

An explicit `tailnet://` listener MUST use addresses and identity from
the local Tailscale daemon. The owner restriction applies unless the operator
requests other identified users. `tailnet-serve://` MUST use a private backend
at the configured Unix socket and remove only this socket at shutdown.
The operator manages the Serve route in the local daemon. Only a verified
privileged proxy may assert a source address. The daemon MUST confirm its identity.
No listener MAY use a public wildcard interface. A custom daemon socket MAY
be selected at startup. These options MUST respect network device policy.

## macOS audio

### MEDIA-HAL-001 — Core Audio driver

The optional HAL bundle MUST expose a virtual microphone and a virtual
speaker. Streaming MUST support mono 16 kHz microphone samples and stereo
48 kHz speaker samples, preserve channel order, bound buffering and return
silence on underrun. Devices MUST report coherent stream formats, object
ownership, timestamps and running state. The I/O path MUST NOT allocate,
take a blocking lock or use files or sockets in a real-time callback.

### MEDIA-HAL-002 — Server and CLI

The macOS server MUST route owned microphone and speaker streams to the
virtual devices only. Missing devices, permission failures and busy streams
MUST be reported without substituting a physical device. A disconnected
owner MUST release the route. The CLI MUST support explicit audio permission
requests and an idempotent install command that validates the bundle before
any privileged installation. Ordinary operation MUST NOT change the default
audio devices, elevate privileges or restart the audio service.

### MEDIA-HAL-003 — Physical host acceptance

Verification: manual

On a disposable Mac, install the signed bundle as documented, reload the system
audio service, check the two devices in Audio MIDI Setup and confirm the default
output is unchanged. Send a test WAV to the virtual microphone and record it in
a consenting application. Play a stereo test signal to the virtual speaker and
record it with `nemo speaker record`. Repeat after detaching. Remove the test
bundle on that machine. Do not select or record the physical microphone.
