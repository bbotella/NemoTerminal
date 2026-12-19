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
  the API as the plugin, which sees every session without attaching.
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

## When a plugin fails

A plugin that fails to load is turned off and reported, and everything else carries on. A plugin that
fails three times in a row (actions, handlers or finder sources) is also turned off. It stays off until
the configuration is loaded again: `nemo config reload`, or a server restart. `nemo config check`
lists the plugins and their state, and the UI shows the problems with the configuration's.

A plugin installed with `nemo plugin install` is pinned to the files it was installed with. If those
files change, the plugin is refused until it is updated or installed again.
