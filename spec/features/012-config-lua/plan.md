# 012 plan: the config file

## Packages
- `internal/lua` (new; imports `pkg/proto`, `pkg/clientcore` and gopher-lua only, ARCH-BOUNDARY-001):
  - `keys.go`: key notation parser and canonical form (KEY-NOTATION-001, KEY-SEQ-001, KEY-MODE-001).
  - `value.go`: Lua ↔ JSON conversion (LUA-JSON-001).
  - `lua.go`: the sandboxed Lua 5.1 state, `Caller`, diagnostics, shared builders (`rex.layout`,
    `rex.json`, `rex.match`, proxy tables).
  - `api.go`: the `rex` table and its availability rules for configs and scripts (CFG-LOAD-003/004).
  - `config.go`: `LoadConfig`, `Config` (bindings, removals, modes, actions, settings, diagnostics),
    `RunAction` and `Keymap` (CFG-KEYMAP-001..003).
- `internal/server/zz_config.go` (new): the per-server config state (generation, last good and last read
  config), `client.keymap`, `client.action`, `client.perform`, `client.set_script`,
  `server.config_reload`, and the `config` field of `server.status`. Registered from its own `init`,
  which runs after `methods.go`'s (file order). `server.go` calls `s.loadConfig()` once in `New`.
- `internal/cli/config_cmd.go` (new): `config check|reload`, `keymap`, `actions`.

## Key decisions (constitution check)
- §5.2: Lua 5.1 by `github.com/yuin/gopher-lua` v1.1.2 (MIT, pure Go). The reference's syntax error
  text matches gopher-lua's, so messages line up without rewriting.
- §6.2: the Lua host talks to a server only through `Caller`; the server passes an in-process caller
  bound to the requesting connection, scripts a `clientcore` connection.
- One Lua state per config load. Each action run gets its own coroutine (thread) of that state and a
  mutex lets one run execute Lua at a time; a run gives the mutex up while it waits on the server, a
  program or a pipe (LUA-ACTION-005). A reload swaps the state and never waits for a running action.
- Diagnostics keep absolute sources internally and are made relative to the config directory when
  reported, as the reference does.

## Test plan
- Unit (`internal/lua`): key notation table, load diagnostics, bind/unbind/mode semantics, action
  schemas, settings, keymap merge and warnings, failed loads.
- Unit (`internal/server`): reload generations, `keymap_changed` to every connection, status, keymap
  reply shape, last-good on failed reload, `client.perform`, `client.set_script`.
- Conformance (`spec/behavior/config-keymap.txtar`): `keymap`, `config reload`, `config check`, in all
  three modes.
