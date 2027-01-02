# nemo

[![CI](https://github.com/bbotella/NemoTerminal/actions/workflows/ci.yml/badge.svg)](https://github.com/bbotella/NemoTerminal/actions/workflows/ci.yml)

nemo is an open-source terminal multiplexer: a server that keeps your shells, programs and their
scrollback alive, and a CLI to create, arrange, script and inspect them. It speaks the same control
protocol as [Rex](https://www.superlogical.com/rex/docs/what-is-rex) and accepts its CLI commands,
configuration and environment, so scripts, agents and tools written for Rex work with nemo. Its window
manager today is [Ghostty](https://ghostty.org): nemo mirrors a session into Ghostty's tabs and splits.

nemo is an independent project, not affiliated with or endorsed by Superlogical.

## Status

This development branch targets **Rex Server 1.1.0-preview.5** (API revision 77).
It adds the Windows server and CLI, optional networking with Tailscale or
device pairing, and the macOS audio driver. Use the
[platform guide](docs/platforms.md) to build them and configure access.
These features are newer than [0.11.0-rc.1](https://github.com/bbotella/NemoTerminal/releases/tag/v0.11.0-rc.1).
Server and client negotiate a common revision. The test suite also exercises older clients
at revision 31. See the [preview guide](docs/rex-preview.md) for examples and the
[compatibility notes](spec/deviations.md) for remaining differences. See the
[changelog](CHANGELOG.md) for the contents of each published version.

Phase 1 is a shared Go client core and native apps for macOS, iOS, Linux and Windows. Its first client,
the full-session terminal UI of `nemo attach` (Option A in the roadmap), is implemented, with its
client configuration, templates and plugins; it uses
[libghostty-vt](spec/architecture/libghostty-vt.md) as its terminal engine in builds that have it.

## Features

- **Sessions that outlive the terminal.** Sessions, windows (tabs) and panes run in a background
  server. Detaching and reattaching preserves running processes and scrollback. After a server
  restart, nemo restores the layout and working directories. Shells start fresh, with an empty
  screen and no saved scrollback.
- **Scriptable from the shell.** `new`, `run`, `split`, `send`, `send-key`, `capture`, `wait`, `events`,
  `move`, `swap`, `zoom`, `kill`, and the rest of Rex's commands, with `--json` output where Rex has it.
- **Lua configuration.** `~/.config/nemo/init.lua` sets key bindings, modes, actions, settings and
  event hooks (`rex.bind`, `rex.action`, `rex.on`, `rex.set`, ...); `nemo do` runs Lua against the
  server.
- **More than shells.** Use `block new` to browse files, view documents or run a custom Lua
  or process block. Use `-H` to place a pane on a registered host while keeping the session local.
- **Program status and resume.** Programs can report their status (OSC 7501), which shows in `ls` and
  events, and how to resume themselves (OSC 7577), which nemo uses to relaunch them after a restart.
- **Agent-friendly.** `nemo skill setup` teaches coding agents how to drive nemo; the server's API is
  self-describing (`nemo api list`, `nemo api describe`).
- **Ghostty as the window manager.** `nemo ghostty` shows a session as Ghostty tabs and splits and keeps
  them in step with the layout and focus, reconnecting when the connection drops.
- **A session in any terminal.** `nemo attach` shows a whole session in the terminal you are in: its
  windows as tabs, its panes and floating panes, the other sessions in a sidebar. It has no prefix key:
  its keys use cmd and ctrl+shift (with a terminal that speaks the kitty keyboard protocol), and every
  one is an action you can rebind. ctrl+shift+p (or shift+cmd+p) opens a palette that finds and runs any
  action; ctrl+shift+s, ctrl+shift+o and ctrl+shift+j find a session, a tab or a pane. The mouse
  focuses, resizes splits and moves floating panes, and reaches programs that ask for it (hold Shift to
  keep it for the UI). Scrolling up with the wheel, or ctrl+shift+h, freezes a pane on its history:
  move with vi-like keys, search with `/` and `?`, select with `v`, `V` or ctrl+v (or by dragging) and
  copy with `y`, to the system clipboard (OSC 52) and for ctrl+shift+y. Everything the UI shows and
  every key it takes is set in one plain file, `~/.config/nemo/client.lua` (settings, colours, border
  characters, text formats, key bindings, and a prefix key for terminals that cannot report cmd and
  ctrl+shift keys): `nemo config client` writes it with every default commented out, `nemo config
  check --client` checks it, and the UI loads it again when it is saved. Opened again, with no session
  named, the UI comes back to the session it showed last, with the sidebar as you left it, the
  palette's recent actions, what you copied, and scroll mode where it was. Closing the terminal detaches
  cleanly, as ctrl+shift+q does. What you copied is kept on disk, readable only by you, unless
  `settings.save_clip = false`. Templates lay out a tab or a whole session in advance (each pane's
  command, directory and label, with arguments such as a project directory): declare them in
  `client.lua` or, for every client of a server, in its init.lua, then open one with ctrl+shift+p
  "New tab from template", or `nemo new --template NAME`; one named `default` is what new tabs and
  sessions get; "Apply template" rearranges the tab you are in to match one, keeping its programs.
  A terminal may keep some of these keys for itself: in Ghostty, `nemo
  ghostty config` prints the lines that hand them to the UI (cmd+t, cmd+d, cmd+w, cmd+shift+p and
  others; they then apply to every Ghostty window, so keep them in a file of their own and add it with
  `config-file`). In other terminals, unbind the same keys in their settings. Plugins add status-bar
  segments, panels, finder sources (ctrl+shift+g) and actions (see [Configuration](#configuration)).
  A dropped connection is retried until it comes back, keeping the screen. It works with a Rex server
  too, in builds with libghostty-vt. `nemo attach -b PANE` shows a single pane instead. The design is in
  `spec/features/021-tui`.
- **Other machines.** Reach a server over SSH by address or by a host's label, install one there, and
  copy files to and from it with `nemo cp`, and forward ports and sockets either way with `nemo forward`.

## Install

[Homebrew](https://brew.sh) installs the stable version and its shell
completions on macOS and Linux. For Windows or the latest development features,
follow the [source build instructions](docs/platforms.md).

```sh
brew install bbotella/tap/nemo
```

The [published candidates](https://github.com/bbotella/NemoTerminal/releases) have
archives for macOS on Apple Silicon (`darwin-arm64`) and for Linux on x86-64 and arm64 (`linux-amd64`,
`linux-arm64`, static binaries that need no libraries), built with the libghostty-vt engine. Unpack one
and put `nemo` on your `PATH`, for example:

```sh
v=0.11.0-rc.1 t=darwin-arm64
curl -fsSLO https://github.com/bbotella/NemoTerminal/releases/download/v$v/nemo-$v-$t.tar.gz
tar -xzf nemo-$v-$t.tar.gz
install nemo-$v-$t/nemo ~/.local/bin/
# Optional. Install this link to use the browser integration.
ln -s nemo ~/.local/bin/nemo-open
```

`SHA256SUMS` in the release lists the archives' checksums. The macOS binary
has an ad hoc signature and is not notarized. macOS may block a downloaded binary.

To build the release candidate from source, use Go 1.27 or later.

```sh
go install github.com/bbotella/NemoTerminal/cmd/nemo@v0.11.0-rc.1
```

or, from a checkout:

```sh
git clone --branch v0.11.0-rc.1 https://github.com/bbotella/NemoTerminal.git
cd NemoTerminal
go build -o nemo ./cmd/nemo
```

These builds are pure Go: no C toolchain is needed. They have the cvt engine only; see
[Terminal engines](#terminal-engines) for building with libghostty-vt, as the releases are.

Optionally, install nemo's terminal type so programs in its panes get the right capabilities:

```sh
nemo terminfo setup
nemo terminfo host install build.example.com   # and on a machine you ssh to
```

Inside a pane, ssh announces `xterm-256color` to other machines unless they have the entry; `terminfo host
install` puts it there and lists the machine.

## Quick start

The server starts on first use, so any command works right away:

```sh
nemo new work                          # create a session labelled "work"
nemo run -s work -- htop               # run a program in a new window
nemo split -s work --split right -- tail -f /var/log/system.log
nemo ls                                # list sessions
nemo send -s work 'make test' && nemo send-key -s work enter
nemo capture -s work                   # print the focused pane's screen and scrollback
nemo attach -s work                    # show the session here; ctrl+shift+q detaches
nemo attach -s work -b editor          # show one pane here; Ctrl-] detaches
nemo ghostty -s work                   # mirror the session into Ghostty
```

To work with sessions on another machine, give an `ssh://` address. nemo runs your own `ssh` (your keys,
agent and `~/.ssh/config` apply), starts your server there if none runs, and forwards a local socket to
it; the far machine needs `nemo` (or Rex) on the PATH that ssh gives commands, or in `~/.local/bin`:

```sh
nemo -S ssh://alice@build.example.com new work
export NEMO_SERVER=ssh://alice@build.example.com   # or make it the default
nemo hosts add build ssh://alice@build.example.com  # or give it a label
nemo -S build ls
```

On a Linux machine with systemd, `nemo server install` starts the server at boot. To set one up from
here, build nemo for that machine and let nemo copy it over; it must be the same version as yours:

```sh
GOOS=linux GOARCH=amd64 go build -o nemo-linux-amd64 ./cmd/nemo
nemo server install --binary nemo-linux-amd64 --label build ssh://alice@build.example.com
nemo -S build ls
```

`nemo cp` copies files to or from a server; server paths start with a colon, or with a host's label:

```sh
nemo cp report.pdf build:docs/       # into ~/docs on build
nemo cp -r ':logs/*.d' ./logs/       # from the default server; quote patterns
```

`nemo forward new` forwards ports and Unix sockets through a server, as `ssh -L` and `-R` do, until you
stop it. The forwards are blocks in a session, so they survive a dropped connection, and running the same
command again takes over the ones a killed run left; `nemo forward ls` and `close` manage them:

```sh
nemo -S build forward new -L 5432:localhost:5432   # reach build's database from here
nemo -S build forward new -R 8080:localhost:3000   # let build reach a dev server running here
```

For a single forward there are shorthands. `nemo forward open` makes one to a URL, host:port or port that
the server reaches, or to the port a program in a terminal listens on, then prints and opens its URL
(through `$BROWSER` for web pages). `nemo forward share` makes one the other way and prints where the
server listens:

```sh
nemo -S build forward open http://localhost:8080/   # build's web app, in your browser
nemo -S build forward open dev                      # whatever the "dev" pane is serving
nemo -S build forward share 3000                    # prints the address on build that reaches port 3000 here
```

Every nemo terminal has a private `SSH_AUTH_SOCK` link, which normally leads to the SSH agent of the
server's machine. `nemo forward ssh-agent` lends your local agent to all the terminals of a session
instead, open ones included, until you stop it, much like `ssh -A`:

```sh
nemo -S build forward ssh-agent -s work   # git push from build's panes signs with your keys here
```

Run `nemo --help`, or `nemo COMMAND --help`, for every command and option. `nemo server status`
shows the server's state, and `nemo server stop` stops it; sessions are restored when it starts again.

## Configuration

nemo reads `$XDG_CONFIG_HOME/nemo/init.lua`, or `~/.config/nemo/init.lua`. A few of its settings:

```lua
-- Limits on the session tree; 64 of each by default, as in Rex.
rex.set("limits.sessions", 200)
rex.set("limits.windows", 100)
rex.set("limits.panes", 32)

-- What panes see in TERM_PROGRAM and TERM_PROGRAM_VERSION ("nemo" by default).
rex.set("terminal.program", "nemo")
```

`nemo config check` parses the file and reports problems without touching the server, and
`nemo config reload` makes a running server load it again. The settings and APIs are specified in
[`spec/features/012-config-lua`](spec/features/012-config-lua/spec.md) and
[`015-lua-scripts`](spec/features/015-lua-scripts).

Plugins add actions, key bindings, templates, finder entries and event handlers in Lua. A server
plugin runs inside the server for every client; a client plugin runs inside `nemo attach` and can also
draw status bar segments, tab decorations and floating panels. Put one in
`~/.config/nemo/plugins/NAME/`, or install one with `nemo plugin install GIT-URL[@TAG]` (or a tarball
URL), which shows what it is, asks, and pins the exact commit in `plugins.lock`; `nemo plugin ls`,
`update`, `disable` and `remove` look after them. [docs/plugins.md](docs/plugins.md) explains how to
write one.

## Compatibility with Rex

- nemo implements Rex's control protocol (`rex.control.v1`), CLI, Lua API, environment variables
  (`REX_*` as well as `NEMO_*`), block types and on-screen protocols.
- nemo keeps its own state: its socket is `~/Library/Application Support/nemo/server.sock` on macOS and
  `$XDG_RUNTIME_DIR/nemo/server.sock` on Linux, so it can run alongside Rex.
- Remote hosts can use SSH, a local helper, Tailscale or a paired device. Native
  invitations work between Nemo installations. Mixed pairing with Rex needs
  an installed `rex-net-pair` helper. The Windows ZIP uses cvt. See the
  [platform guide](docs/platforms.md) and [full list of differences](spec/deviations.md).
- The Rex Mac app (1.0.1) works with a nemo server built with the libghostty-vt engine, as the release
  binaries are (see [Terminal engines](#terminal-engines)): add it as a remote host by its socket path (File → Add Remote
  Host…, or `rex hosts add LABEL unix:///path/to/server.sock`), and its sessions show up in the sidebar,
  where you can open panes, type in them and split them. The app owns the panes it shows, so their size
  follows its window; focus, paste, mouse and wheel events reach the program as in a local terminal. Panes
  of the cvt engine, and plain `go build` binaries, refuse Rex's terminal stream (`rex.data.terminal.v1`) and offer
  nemo's own (`nemo.data.terminal.v1`), which `nemo attach` uses with either engine.
- For file transfers, use `rex cp` or `nemo cp`. Clients can also use the terminal's
  `list_dir`, `upload_begin`, `download_begin` and `drop` methods. The file browser can
  supply a drag or receive a drop.
- The other way round, `nemo attach -S unix:///path/to/rex/server.sock` shows a Rex server's sessions:
  the full-session UI reads Rex's terminal stream and needs a build with libghostty-vt. Use
  `-s SESSION` to choose a session. The single-pane mode (`-b BLOCK`) requires a nemo server.
  Templates, finder sources and server plugins are specific to nemo.

### Performance

Measured on an Apple M1 Ultra against Rex 1.0.1, median of three runs, for both builds (the plain
`go build`, whose engine is cvt, and `-tags ghostty`, whose engine is libghostty-vt); CPU and memory are
the server process's. Another job shared the machine during part of the full run, so the rows it may
have touched were measured again on their own:

| | Rex | nemo (cvt) | nemo (libghostty-vt) |
|---|---|---|---|
| Startup | 55 ms | 29 ms | 29 ms |
| Idle memory | 41 MiB | 18 MiB | 19 MiB |
| Control call, one at a time (p50) | 130 µs | 47 µs | 48 µs |
| Control calls from 16 connections at once | 44,800/s | 51,400/s | 52,400/s |
| Create a session (p50) | 17 ms | 3.8 ms | 3.8 ms |
| `ls` from the CLI (p50) | 26 ms | 9.5 ms | 9.2 ms |
| Key echo, typed / back to back (p50) | 1.20 / 0.44 ms | 0.76 / 0.30 ms | 0.69 / 0.29 ms |
| CPU to print 3M short lines | 2.9 s | 1.5 s | 0.7 s |
| CPU to print 86 MiB of base64 | 1.4 s | 2.6 s | 1.1 s |
| 32 panes printing at once: CPU, peak memory | 116 s, 2.1 GiB | 28 s, 260 MiB | 26 s, 2.0 GiB |
| 20 panes with full scrollback: CPU, peak memory | 197 s, 1.3 GiB | 61 s, 408 MiB | 53 s, 1.3 GiB |
| `cp` of a 256 MiB file, up / down | 770 / 1,462 MiB/s | 1,920 / 1,987 MiB/s | 1,842 / 1,838 MiB/s |
| `cp` of 2,000 small files | 13 s | 0.27 s | 0.26 s |
| `forward`, bulk, up / down | 1,552 / 2,041 MiB/s | 2,119 / 2,217 MiB/s | 2,081 / 2,234 MiB/s |

With 16 connections calling at once, the slowest calls (p99) take about as long on both, 1.2 ms. The cvt
engine parses dense output, such as base64, more slowly than Rex. With the
libghostty-vt engine, macOS charges about what Rex is charged for a full scrollback, and the server keeps
compressing it for up to 30 s after output stops (0.4 s of CPU). The harness is
[`tools/bench`](tools/bench); it starts each server isolated from your own.

## Terminal engines

Each pane runs a terminal emulator inside the server. nemo has two:

- **cvt**, a pure-Go engine (a patched copy of [charm.land/cvt](https://github.com/charmbracelet/cvt) in
  `third_party/cvt`). Every build has it, and it is the only engine of a plain `go build`.
- **libghostty-vt**, Ghostty's terminal library, through cgo. It parses output faster and produces
  Ghostty's native snapshots, which Rex's terminal stream starts with. Builds made with the `ghostty` tag
  have it and use it by default, and keep cvt as a fallback: `rex.set("terminal.engine", "cvt")`.

To build with libghostty-vt (this fetches a pinned Zig toolchain and libghostty-vt release into
`~/.cache/nemo/ghostty`, checks their SHA-256 sums, and builds the library there):

```sh
make ghostty
PKG_CONFIG_PATH=<the path it prints> go build -tags ghostty -o nemo ./cmd/nemo
```

With libghostty-vt, nemo also serves Rex's own attach stream (`rex.data.terminal.v1`), and compresses a
quiet pane's history: eight full scrollbacks take about 41 MiB once quiet, against 154 MiB with cvt.
Release binaries are built with it; see
[`spec/architecture/libghostty-vt.md`](spec/architecture/libghostty-vt.md) for the measurements and the plan.

## Development

nemo is spec-driven: every behaviour is a numbered requirement in [`spec/`](spec/README.md), every
requirement is covered by tests, and [`spec/constitution.md`](spec/constitution.md) sets the rules,
including the clean-room rules for working from Rex's public behaviour.

```sh
make check          # gofmt, go mod tidy, vet, spec tracing, race tests, fuzzing, conformance
make ghostty-test   # the same tests with the libghostty-vt engine (needs make ghostty)
```

CI (`.github/workflows/ci.yml`) runs `make check`, a build without cgo, and `make ghostty-test` on Linux
(x86-64 and arm64) and macOS for every push to `main` and every pull request.
On `feature/platforms` the [platform checks](.github/workflows/platforms.yml)
also test the extracted Windows packages on x64 and ARM64, the optional
Windows x64 Ghostty engine, private network fixtures and macOS audio.

Releases are made by pushing a tag `vX.Y.Z` (`vX.Y.Z-rc.N` for a pre-release): the release workflow
(`.github/workflows/release.yml`) builds each archive with `tools/release/build.sh`, smoke-tests it and
publishes the release with `SHA256SUMS` and the tag's section of `CHANGELOG.md` as its notes.
`tools/release/build.sh VERSION TARGET` builds one archive locally; the Linux targets cross-compile from
any host with the pinned Zig. The Homebrew tap, [bbotella/homebrew-tap](https://github.com/bbotella/homebrew-tap),
checks every hour for a new release (pre-releases aside), writes its formula with
`tools/release/formula.sh VERSION SHA256SUMS`, tests it on macOS and Linux and commits it; run its
update workflow by hand (`gh workflow run update.yml -R bbotella/homebrew-tap`) to skip the wait.

The conformance suite (`conformance/`) runs the same scripts against nemo and, when it is installed,
the real Rex. Each run has an isolated home and socket. `make conformance` also
pairs each CLI with the other server. To run just the nemo CLI against Rex,
use `NEMO_IMPL=nemo-cli go test -count=1 ./conformance`.

| Path | What is there |
|---|---|
| `cmd/nemo` | the binary: server, CLI and attach client in one |
| `internal/server` | the server: session tree, PTYs, persistence, events |
| `internal/cli` | the commands |
| `internal/lua` | `init.lua` and Lua scripts |
| `internal/vt` | the terminal engines behind one interface |
| `pkg/proto`, `pkg/clientcore` | the wire protocol and a client library |
| `conformance/` | scripts run against nemo and Rex |
| `spec/` | requirements, protocols, architecture notes and deviations |
| `tools/` | the benchmark, spec tracer and other development tools |

Contributions are welcome under a DCO sign-off (`git commit -s`).

## License

Apache License 2.0; see [LICENSE](LICENSE). Third-party notices are in [NOTICE](NOTICE).
"Rex" is a product of Superlogical, and its name is used here only to describe compatibility.
