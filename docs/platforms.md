# Windows, Tailscale, device pairing and macOS audio

These features are in development on [feature/platforms](https://github.com/bbotella/NemoTerminal/tree/feature/platforms).
Both published 0.11.0 release candidates predate them. Check `nemo version`
and `nemo server status --json` if an older server is still running.

## Get a matching set of binaries

Build from this checkout with Go 1.27 or later. This example builds the
portable server and CLI and the optional network helper.

```sh
go build -mod=readonly -o nemo ./cmd/nemo
CGO_ENABLED=0 go build -mod=readonly -tags ts_omit_logtail,ts_omit_netlog -o nemo-net ./cmd/nemo-net
```

On Windows use PowerShell in the checkout.

```powershell
$env:CGO_ENABLED = "0"
go build -mod=readonly -o nemo.exe ./cmd/nemo
go build -mod=readonly -tags "ts_omit_logtail,ts_omit_netlog" -o nemo-net.exe ./cmd/nemo-net
.\nemo.exe version
```

For the optional macOS driver, use the packaged build below. The package
command needs the macOS SDK on Apple Silicon. On Linux and macOS it builds
the libghostty-vt engine and writes a tar archive. The Windows targets
produce ZIPs with the pure Go cvt engine. Choose one target per invocation.

```sh
tools/release/build.sh 0.11.0-dev darwin-arm64 dist
tools/release/build.sh 0.11.0-dev linux-amd64 dist
tools/release/build.sh 0.11.0-dev linux-arm64 dist
tools/release/build.sh 0.11.0-dev windows-amd64 dist
tools/release/build.sh 0.11.0-dev windows-arm64 dist
```

Keep `nemo-net` beside `nemo`. Put both in a directory controlled by
the server account or the system administrator. On Unix, neither the
directory nor the executables may be writable by the group or by others.
The network helper starts on demand. A saved approval can restart it.
It uses the local server's private state directory for device keys, grants
and Tailscale node identities. Keep that directory private.

## Windows

Use the ZIP matching Windows x64 or ARM64. Extract the entire folder
to a permanent location and add it to your user PATH. The following
examples run in that folder with a modern Windows build that supports
ConPTY. They use the signed-in account and a local named pipe.

```powershell
.\nemo.exe server start --json
.\nemo.exe whoami --json
.\nemo.exe new lab --shell=none -- cmd.exe /d /q
.\nemo.exe send -s lab --submit "echo hello"
.\nemo.exe capture -s lab --trim
.\nemo.exe server logs
```

The endpoint starts with `npipe:////./pipe/`. Use the complete value
from `server status --json` with `-S`. Remote pipe names are rejected.
For a path on the server use the drive letter after the leading slash,
for example `:/C:/Users/me/file.txt`. Quote paths containing spaces.
`NEMO_RUNTIME_DIR` selects an independent local server. Give test servers
their own `NEMO_STATE_DIR` as well.

`nemo server install --user` starts your server at sign-in. From an
administrator console, `nemo server install` installs a delayed service
for the current user, grants the service logon right and, on first
installation, prompts for the Windows password on the console. Never put
that password on the command line. Supply startup options after `--`.
Reinstalling without `--` preserves existing options. Use `--` alone to
clear them. `nemo server uninstall` removes this account's startup entries.
Stop a server launched at sign-in separately with `nemo server stop`.
A service installation changes machine settings. Test it on a disposable
machine before deploying it.

The portable build supports the control API, ConPTY, file transfers
and Nemo's terminal stream. A graphical client that requires
`rex.data.terminal.v1` needs libghostty-vt. To build it locally on
Windows x64 or ARM64, use native Go, PowerShell 7, `tar.exe` and
`pkg-config.exe` (e.g. from MSYS2). The script downloads the pinned
Zig toolchain, library and dependencies and verifies their checksums.

```powershell
.\tools\ghostty\test-windows.ps1 -Cache "$env:LOCALAPPDATA\NemoVT"
```

The script tests and prints the path to the resulting `nemo.exe`.
For local use, put it and a copy named `nemo-open.exe` in a new directory
with the matching `nemo-net.exe`. Start a new server from that directory
to use the new engine. The Windows ZIP remains portable. This branch
does not ship a Windows GUI or an MSI.

### SSH to or from Windows

Use `nemo -S ssh://USER@HOST ls` after ordinary SSH works without a
password prompt. Keep host verification enabled. Configure the remote
account's noninteractive PATH to find `nemo` or `rex`. Install the
server on the Windows host first. An existing Microsoft OpenSSH service
can reach the local named pipe through the remote CLI's standard streams.
The default endpoint works in both directions. An explicit Unix socket
path in the URL requires Unix on both ends.

A Rex client looks for `rex`. To direct that client to Nemo, the server
account needs a `rex.exe` alias for `nemo.exe` in its remote PATH. Use a
separate test directory and avoid replacing an existing Rex installation.
Set `NEMO_AUTOSTART=0` in that account's environment to require a running
Nemo server. No control port or network pipe needs to be exposed.

## Tailscale

Choose a dedicated node or the machine's existing daemon. Review
`nemo server device-policy` before enabling either. Remote users who
are admitted to the personal server can run programs as its account.

### Dedicated node

```sh
nemo server tailscale on --hostname studio
nemo server status --json
nemo server tailscale login
nemo server tailscale pair
```

Check `tailscale.state` before requesting a login. If sign-in is needed,
follow the URL on the server or request one with `login`. Enrollment
is asynchronous. Inbound access requires MagicDNS, HTTPS certificates
and a tailnet policy allowing the connection. Wait for
`tailscale.https.state` to be `available`. The `pair` subcommand above
shows the HTTPS address as a QR code. It does not create a device grant.
Connect from another authorized machine with `nemo -S https://HOST.ts.net ls`,
using the actual DNS name.

- By default only the node owner's untagged devices are eligible. Use
  `--allow-tailnet-members` to admit other identified peers permitted by
  tailnet policy. Advertising `--advertise-tag tag:NAME` requires it.
  Repeating `on` updates access and outbound rules, including their defaults.
- To enroll without a browser, use `--auth-key-file FILE` or
  `--auth-key-file -` and supply the key on stdin. Each `--control-url`
  has a separate saved login. Switch the node off before changing the URL.
  Use `nemo server tailscale rename NAME` to change its DNS label.
- `--outbound` also allows the local server to dial peers in its network
  map. `nemo -S tailscale://HOST.ts.net ls` explicitly uses that route.
  TLS verification still uses the destination hostname.
- `nemo server tailscale off` disconnects clients and keeps the login.
  To forget it, run `nemo server tailscale logout` **while the node is on**.
  Logging out when already off keeps the saved login.
- To request a node at server startup use `nemo server start --tailscale --tailscale-hostname studio`. Node options at startup use the
  `--tailscale-` prefix. A running server ignores new startup options.
  The interactive commands above apply to an existing server.

### Existing daemon

```sh
nemo server start --extra-listen tailnet://:7297
```

The server binds the daemon's Tailscale addresses and checks the caller
with WhoIs. The daemon owns its login, network policy and routes. Use
`--tailscaled-socket PATH` to select its LocalAPI socket. The default
admission rule is owner only. `--tailnet-allow-identified` allows other
identified peers permitted by the tailnet.

On Unix, `--extra-listen tailnet-serve:///absolute/path/to/nemo.sock`
creates a private Unix socket for a separately configured Tailscale Serve
proxy. Use a private parent directory and a fresh path. Only a root-owned
proxy with matching daemon identity information is accepted. An existing
socket is left untouched. Nemo does not configure Serve or Funnel.

## Local device pairing

An invitation authorizes a device to use this server after you approve
it. Both installations need a running local server. There is no account
sign-in for this flow. The encrypted transport can use an external relay,
so local pairing does not imply offline or LAN-only operation.

1. On the host run `nemo pair --name studio`. Keep the link and QR code
   private. The invitation expires after five minutes.
2. On the second machine run `nemo pair - --name studio`. Paste the
   invitation and finish stdin with Ctrl+D on Unix or Ctrl+Z and Enter on
   Windows. You can also pipe the invitation from a trusted source.
3. Compare all six digits on the two devices. Approve on the host only
   if they match and you recognize the device.
4. On the second machine use `nemo -S studio whoami` and `nemo -S studio ls`.
   Use the label shown by the joining command if you chose a different one.

For separate approval, `nemo pair --no-wait` and `nemo pair --json` leave
the window open. On the host use `nemo pair list`, `nemo pair confirm CODE`,
`nemo pair reject CODE` or `nemo pair close`. A confirmed invitation is
consumed. Use `nemo pair remove DEVICE` to revoke a grant and disconnect
that device. On the other machine `nemo hosts remove studio` forgets the
saved connection. These are separate operations.

### Pairing with Rex

The native Tailcat format works between Nemo installations. Rex preview
clients require their own invitation format. If the Nemo machine already
has a trusted `rex-net-pair` executable from the matching Rex server,
select it **at Nemo server startup**, on whichever side runs Nemo.

```sh
nemo server start --pair-helper /absolute/path/to/rex-net-pair
```

On Windows give the full path to `rex-net-pair.exe`. A matching installed
helper beside Nemo or under `nemo/net` or `rex/net` in the configuration
directory can be discovered automatically. `--pair-helper native` selects
Nemo for new invitations. Existing host approvals retain their original
transport. If a helper goes missing, restore the matching executable and
restart. A link cannot specify a program to run. No Rex binary is in
the packages.

The host can admit a guest stream for an already forwarded block. Guest
access is bound to the approved client, block and issuer, and expires
after five idle minutes. The ordinary relay remains available.

## macOS audio

Use a matching `nemo` and `NemoAudio.driver` from one Apple Silicon package.
The package embeds a digest of the signed driver and its adapter. Local
signatures are ad hoc. The development package is not notarized. Do not
disable platform protections to install an untrusted build.

```sh
./nemo microphone install --check
```

This verifies the package without installing it. To install on the
**server Mac**, run `sudo ./nemo microphone install`. This places the
driver in `/Library/Audio/Plug-Ins/HAL/NemoAudio.driver` and briefly
interrupts system audio to reload Core Audio. Use `--no-restart` to
defer the reload. Repeating an unchanged installation skips the reload.
After upgrading, use the installer from the matching new package.

The application on the server selects **Nemo Microphone** as its input
or **Nemo Speaker** as its output. The driver also exposes two hidden
endpoints for Nemo. It does not select the system default or fall back
to a physical microphone. To receive speaker samples, run
`nemo microphone access` locally on the Mac and respond to the system
permission dialog if needed. Ordinary streaming never asks for consent.

With a session called `lab`, send a mono 16 kHz 16-bit PCM WAV or use
`-` for signed little-endian raw input. Add `--wait` to wait for a listener.
The recorder saves stereo 48 kHz PCM and refuses to replace an existing file.

```sh
nemo microphone send -s lab --wait input.wav
nemo microphone status -s lab
nemo speaker record -s lab --duration 5s output.wav
nemo speaker status -s lab
```

Sending or recording creates the corresponding block if needed. Each
direction has a single stream owner. A busy device requires closing its
other stream first. If the reported problem is `driver_mismatch`, compare
the package and installed version before reinstalling. If it is
`driver_inactive`, check that Core Audio has reloaded both devices.

To remove the driver, stop its streams, switch applications away from
both virtual devices, move only `NemoAudio.driver` out of the system HAL
directory as an administrator, then reload Core Audio when convenient.
Linux uses its existing PulseAudio-compatible backend. Windows can act
as an audio client but has no virtual audio driver in this build.
