# Using the Rex Server preview features in nemo

This branch targets [Rex Server 1.1.0-preview.5](https://www.superlogical.com/rex/changelog?platform=server)
and its revision 77 control protocol. The macOS app and the server have separate
release numbers. These examples use the nemo CLI. The corresponding Rex CLI can
also connect to the server's socket.

## Try a session

Use an unused session name. The following example starts `cat` so that submitted
lines are echoed without executing them as shell commands.

```sh
nemo new lab --shell=none -- cat
nemo send -s lab --submit 'Hello, lab'
nemo capture -s lab --trim
nemo block new -s lab --label files com.superlogical.fs.browser '{"working_dir":"~"}'
nemo block inspect -s lab files
nemo attach -s lab
```

Use ctrl+shift+q to detach. Press Enter on a file to open it. The browser and viewer have their own keyboard
shortcuts. Press `?` inside the pane or use `nemo block inspect` to see them. Select
a file's viewer by setting `open.handlers` in your Lua configuration. A specific MIME
type takes precedence over a family such as `image/*`. An explicit handler on an
open request takes precedence over both.

Use `nemo block types --json` to see the registered flavors and their option schemas.
`block new` takes an inline JSON object, `@filename` or `-` for standard input. For
example, after creating `~/example.txt` on the server, use

```sh
nemo block new -s lab --label read com.superlogical.viewer.file '{"path":"~/example.txt"}'
nemo block inspect -s lab read
```

File operations use the account running the server. A new server started with
`--no-fs` disables file blocks and transfers. Shell commands still have the
permissions of that account. For automation, use `nemo cp` to copy files or
`session.open_items` to send items to a handler. The API also supports file and
text drops, with separate data streams for transfers.

### Input and capture

`send --submit` pastes a line and presses Enter in a single input operation on the
preview server. `input` also accepts a sequence of text, paste and key parts. Use
`format` with an area to read a rectangle or part of a line. Specify the target
block when the session has multiple panes.

```sh
nemo block call -s lab -b BLOCK input '{"parts":[{"text":"abc"},{"key":"enter"}]}'
nemo block call -s lab -b BLOCK format '{"area":{"from":{"tag":"active","x":0},"to":{"tag":"active","x":2}}}'
```

Replace `BLOCK` with the ID of the `cat` pane from `nemo block ls -s lab`.
Clients can request a specific undo period when closing a block, window or
session. See `nemo api describe block.close` for the request format.

## Run a pane on a second machine

Once the SSH host `studio` is in `nemo hosts` and has a running server, try

```sh
nemo split -s lab -H studio --keep-open -- hostname
nemo block ls -s lab -H studio
nemo block ls -s lab --local
nemo -S studio ls
```

`-H` changes where the block runs. Its pane stays in `lab`. `-S` selects the
server handling the entire command. On reconnect nemo looks for the original
program on the other server. It never runs the command locally as a fallback.
Use `nemo hosts check` to diagnose an unreachable host.

The local server can also dial a custom scheme via `rex-net-SCHEME` beside the
server or in the `nemo/net` or `rex/net` folder under the user's configuration
directory. Install only trusted helpers. The helper and its directory must be
owned by the current user or root and protected from group and other writes.
Custom schemes support outgoing connections. For built-in inbound
connections, [enable Tailscale or pair a device](platforms.md). Both
features require the optional helper in this development build.

A client can request `server.pairing.admit` for a remote block. The server
running the block must support guest access. An explicit request can start
that host's pairing service. Keep the returned address private. The host
handles the device connection, authentication and expiry. If that path is
unavailable, clients can keep using the normal relay. A Nemo host can
both delegate a request and admit a guest for that block. A paired Rex
device needs the matching Rex transport helper on the host.

## Add a Lua block

Place the following in `~/.config/nemo/init.lua` alongside your existing settings.

```lua
rex.plugin { name = "counter", module = "counter" }
rex.bind("J", "org.example.add", { by = 5 })
```

Save the module as `~/.config/nemo/counter.lua`.

```lua
rex.block_type {
  name = "org.example.counter",
  title = "Counter",
  create = function(self)
    self.state.n = self.state.n or 0
  end,
  methods = {
    add = {
      title = "Add", hint = "Add", keys = "j",
      args = { by = "integer?" },
      run = function(self, args)
        self.state.n = self.state.n + (args.by or 1)
        return { count = self.state.n }
      end,
    },
    zero = {
      title = "Reset", keys = "x",
      when = function(self) return self.state.n > 0 end,
      run = function(self) self.state.n = 0 end,
    },
  },
  menu = function(self) return { "add", "zero" } end,
  draw = function(self, frame)
    frame:print(1, 1, "Count " .. self.state.n)
    frame:hints()
  end,
}
```

```sh
nemo config check
nemo config reload
nemo block new -s lab --label score org.example.counter
nemo block call -s lab -b score add '{"by":3}'
nemo block inspect -s lab score
```

The call returns a count of 3 on a fresh counter. In the attached pane, `j`
adds one and `J` adds five. The reset action is available when the count is
positive. Raw writes use the block's own bindings. User and application bindings
apply to interactive client keys. Use the method name directly when scripting.

A module can register several flavors under one creator, including blocks
without a screen. They share a catalog and implement their own methods. Names
such as `input` and `reset` are reserved when any flavor of the creator draws a
screen. Use `menu` as a top-level callback. The first draw can occur well after
the create hook and timers have started. Keep persistent JSON values in
`self.state` and temporary data in `self.cache`. A method can call `self:input`
or `self:pick` to ask the user a question. Drawing callbacks should only render
existing data.

`config check` validates the declaration. The server loads plugin code. Check
`nemo server status --json` and `nemo block types` after reloading. A process
plugin uses `command` with an argument list in place of `module`. Both run
under the server account. Only install code you trust.

## Inspect the server

- `nemo server status --diagnostics` adds process and Go memory, thread and
  terminal statistics. Add `--json` for structured output.
- `nemo server device-policy` reads local administrator settings. Add `--check`
  to compare them with a running server. The server rechecks policy periodically.
- `nemo skill show hosts` prints one topic. `nemo skill show --full` lists all
  topics. Use `nemo completion nu` for Nushell completion.
- `nemo app` launches a graphical client on the local machine. `nemo open` asks
  an attached app to open a URL or file. Set `NEMO_APP` to select an executable.
- A tunnel in a pane displays its endpoints and live traffic. Audio streaming
  on Linux needs a PulseAudio-compatible server and `pactl`. The macOS
  package includes the optional [Nemo Audio driver](platforms.md#macos-audio).

For a session with an audio block, check `nemo speaker status -s lab` before
recording. The duration in `nemo speaker record -s lab --duration 5s lab.wav`
sets a time limit. The virtual speaker skips silent buffers, so five seconds
of wall time can produce a shorter WAV file. Recording never replaces an
existing file.

When you have finished with the example, use `nemo kill lab` to close the test
session and its panes. Remove the example declaration and binding from `init.lua`
if you no longer want the plugin.

For implementation details see [feature 023](../spec/features/023-rex-preview/spec.md),
[validation](../spec/validation.md) and [known differences](../spec/deviations.md).
