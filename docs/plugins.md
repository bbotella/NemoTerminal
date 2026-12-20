# Writing nemo plugins

A plugin adds to nemo in Lua. It has a **server part**, a **client part**, or both:

- The server part runs inside the server, like `init.lua`. It keeps running when no client is
  connected. What it adds (actions, key bindings, templates, finder sources, event handlers) works
  from every client: the terminal UI, `nemo attach -b`, the Ghostty bridge and `nemo do`.
- The client part runs inside the terminal UI (`nemo attach`), only while it runs. It can draw: status
  bar segments, tab decorations, overlays.

The two parts talk through actions and events.

## Layout

A plugin is a directory named after it:

```
plugins/
  plugins.lock        what was installed from where, and what is turned off
  tally/
    plugin.json       the manifest
    server.lua        the server part, if any
    client.lua        the client part, if any
```

Server plugins live in `plugins/` next to the server's `init.lua` (`~/.config/nemo/plugins/`).
Client plugins live in `plugins/` next to `client.lua`.

`plugin.json`:

```json
{
  "name": "tally",
  "version": "0.1.0",
  "description": "Counts the tabs you open",
  "kind": "server",
  "api": 1,
  "homepage": "https://example.org/tally"
}
```

- `name` must match the directory. It uses a-z, 0-9 and `_`, and starts with a letter.
- `kind` is `server`, `client` or `both`.
- `api` is the plugin API revision the plugin needs. This version of nemo offers revision 1. A plugin
  that needs a newer one is refused, and nemo says so.

A plugin's directory may not hold symbolic links: nemo refuses a plugin that has one, so that a
plugin's files are the ones in its directory.

A plugin placed by hand is turned on. `nemo plugin disable NAME` turns it off, and the lock file
records that.

## Names

Everything a plugin declares is named under the plugin's name, so two plugins can never replace each
other's actions:

| The plugin `tally` writes            | It becomes          |
|--------------------------------------|---------------------|
| `rex.action{ name = "count", … }`    | action `tally.count` |
| `rex.template{ name = "dev", … }`    | template `tally.dev` |
| `rex.finder{ name = "tabs", … }`     | finder `tally.tabs`  |
| `rex.mode("nav")`, `"nav/j"`         | mode `tally-nav`     |
| `rex.bind("ctrl+t", "count")`        | ctrl+t runs `tally.count` |

A binding that names a dotted action (`ui.new_tab`, `other.thing`) keeps that name. Bindings in
`init.lua` take priority over a plugin's, and `rex.unbind` in `init.lua` removes a plugin's binding
too.

## The server part

`server.lua` sees the same `rex` table as `init.lua`, with init.lua's limits: each action, handler or
finder call has 30 seconds. The differences:

- A plugin cannot change the server's settings (`rex.set`), take bindings away (`rex.unbind`) or
  declare hosts (`rex.host`). Such lines are reported and skipped.
- A plugin binds keys to actions, not to functions.
- `rex.on(EVENT, function(ctx, ev) … end)` handlers run on the server's events. In `init.lua` they
  do nothing, as in Rex. Handlers run one at a time, in order, on the plugin's own thread. They call
  the API as the plugin, which sees every session without attaching. While a handler's API call
  runs, its plugin hears no events, so a handler is never handed what its own calls caused: a
  `window_created` handler that opens a tab does not run again for that tab. The rule goes by time:
  other clients' events in that moment are missed too, and an event that comes after the call
  returned (a program's exit, say) is heard. A plugin whose handlers
  fall behind by 256 events misses the next ones; `nemo api nemo.plugin.list` counts them as
  `dropped_events`.
- `rex.storage` keeps the plugin's values across restarts, in the server's state directory:
  - `rex.storage.get(key)` and `rex.storage.set(key, value)` (nil removes the key);
  - `rex.storage.session(ID).get/set` for one session (`session()` alone: the one the action runs for);
  - `rex.storage.tab(ID).get/set` for one tab.

  Values are anything JSON can hold. A plugin keeps at most 1 MiB.
- `rex.plugin.name` and `rex.plugin.dir` say which plugin is running and where its files are.

Finder sources give the finder entries to choose from. Choosing an entry runs its action:

```lua
rex.finder{ name = "branches", title = "Git branches", items = function(ctx, query)
  return {
    { text = "main", detail = "default branch", action = "checkout", args = { branch = "main" } },
    "a plain entry",
  }
end }
```

An example:

```lua
-- plugins/tally/server.lua
rex.on("window_created", function(ctx, ev)
  rex.storage.set("tabs", (rex.storage.get("tabs") or 0) + 1)
end)

rex.action{ name = "count", title = "How many tabs have I opened?", run = function()
  return rex.storage.get("tabs") or 0
end }
```

`nemo do tally.count` runs the action from a shell. In the UI the palette offers it as "How many tabs
have I opened?".

## The client part

`client.lua` runs in the terminal UI, in a Lua state of its own and on a thread of its own, so a slow
plugin holds up neither your keys nor the screen. Its table is `ui`.

Declared while the file loads:

| Call | What it adds |
|------|--------------|
| `ui.action{ name, title, description, category, args, run = function(ctx, args) }` | an action, `NAME.x`, in the palette and bindable |
| `ui.bind(KEY, ACTION, ARGS)` | a key binding. A bare action name means the plugin's own; client.lua's bindings stand above it |
| `ui.segment{ name, side = "left" \| "right", every = SECONDS, text = function(ctx) }` | a status bar segment |
| `ui.decorate(function(ctx, tab) return TEXT end)` | text added to each tab's label |
| `ui.finder{ name, title, items = function(ctx, query) }` | a finder source, opened with `ui.find` (ctrl+shift+g) |
| `ui.on(EVENT, function(ctx, ev) end)` | a handler: `focus`, `tab`, `session`, `resize`, a server event's type, or `*` |

A segment's text function returns a string, `{ text = …, style = { fg = "cyan", bold = true } }`, or a
list of either. It runs again after each event the plugin hears, every `every` seconds if set, and when
the plugin calls `ui.refresh()`. A decoration runs for each tab whenever the tabs change.

Called while it runs:

- `ui.call(METHOD, ARGS)` makes a request to the server, as the UI does. It returns the result, or nil
  and a message.
- `ui.run(ACTION, ARGS)` runs any action: the UI's (`ui.new_tab`), a plugin's or the server's. An
  action of another plugin that runs one of yours in turn waits on you while you wait on it, until
  the 10 second limit: keep such calls one way.
- `ui.notify(TEXT)` shows text in the status bar. `print` does the same.
- `ui.context()` gives `session_id`, `window_id`, `block_id`, `width` and `height`. Actions and handlers
  get the same as their `ctx`.
- `ui.pick{ title, items = { … }, done = function(item) end }` asks the user to choose. `item` is nil
  when they cancel.
- `ui.overlay{ title, width, height, draw = function(ctx, size), key = function(ctx, key), mouse =
  function(ctx, ev) }` opens a floating panel over the panes and gives it the keys. `draw` returns its
  lines, each a string or a list of segments. `key` gets `{ key, text, mods }`: returning `"close"`
  closes the panel; returning anything but `true` for escape closes it too. `mouse` gets
  `{ x, y, button, release, motion, shift, alt, ctrl }`, counted from the panel's top left. The
  returned handle has `close()` and `refresh()`.
- `ui.state.get/set`, `ui.state.session(ID).get/set` and `ui.state.tab(ID).get/set` keep values. With
  the ID left out, `session()` and `tab()` mean the current session or tab. The values are saved with
  the UI's own state and come back when it reopens, up to 256 KiB a plugin.

```lua
-- plugins/hello/client.lua
local count = 0
ui.segment{ name = "hello", side = "right", text = function() return "♥ " .. count end }
ui.action{ name = "wave", title = "Wave", run = function() count = count + 1; ui.notify("hi!") end }
ui.bind("ctrl+shift+v", "wave")
```

`nemo config check --client` loads the client plugins too, without a server, and lists them.

## When a plugin fails

A plugin that fails to load is turned off and reported, and everything else carries on. A plugin that
fails three times in a row (actions, handlers or finder sources) is also turned off. It stays off until
the configuration is loaded again: for a server plugin `nemo config reload` or a server restart (a
handler of the old configuration that is running when it reloads finishes on its own, after the
reload), for a
client plugin `ui.reload_config` or a new `nemo attach`. Client plugins run each call within 10 seconds,
and loading within 2. `nemo config check`
lists the plugins and their state, and the UI shows the problems with the configuration's.

## Installing plugins

```
nemo plugin install https://example.org/tally.git@v1.2.0   # a git tag, branch or commit
nemo plugin install https://example.org/glance-1.0.tar.gz  # a tarball (.tar, .tar.gz, .tgz)
nemo plugin ls
nemo plugin update [NAME]
nemo plugin disable NAME     # and enable NAME
nemo plugin remove NAME
```

`install` fetches the plugin, shows its manifest and where it goes, and asks before installing
(`--yes` skips the question). A git source is anything `git clone` takes; `@REF` or `--ref` names a tag,
branch or commit. A tarball may hold the plugin's files or one directory with them, and only plain
files and directories: links, devices and paths that leave the plugin are refused. Sources over plain
`http://`, `git://` or any other transport that does not check the far end, which anyone on the network
path could change, are refused unless they are on
this machine or `--insecure` is given (to `install` and `update` alike); https, ssh and local paths
are taken. git runs with your own git configuration, so your credentials and URL rewrites apply, and
so do any content filters you set up globally (git-lfs, for one).

Where it goes depends on its kind: a server plugin next to the server's `init.lua`, a client plugin
next to `client.lua`, and a `both` plugin to each (once, when the two are the same directory).
`--dir DIR` works on one plugins directory alone. Afterwards `nemo config reload` loads server plugins,
and `ui.reload_config` or a new `nemo attach` loads client plugins.

`plugins.lock` records the source, the ref, the exact commit or the tarball's sha256, and a checksum of
the installed files. A plugin whose files change after that is refused until `nemo plugin update NAME`
puts them back. `update` follows a branch, or no ref, to its newest commit; a tag or commit stays where
it is; a tarball is downloaded again. It shows each change and asks first.

`disable` and `enable` record the choice in `plugins.lock`, for plugins placed by hand too. `remove`
deletes the plugin's directory and its entry; what a server plugin stored stays in the state
directory.
