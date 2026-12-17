# 015 plan: Lua actions and scripts

## Packages
- `internal/lua/config.go`: `Config.RunAction` (ctx, args, result, queued client actions, 30 s limit).
- `internal/lua/script.go`: `Script` runs `nemo do` scripts on one goroutine: top level, then an event
  loop over the connection's events, timers and posted callbacks (exec output). `rex.stop` and the
  timer limit cancel the state's context, which gopher-lua checks at every instruction, so `pcall`
  cannot swallow them.
- `internal/lua/exec.go`: `rex.exec`, `rex.exec.start` (process groups, SIGTERM then SIGKILL),
  lifetime frames (top level, handler, timer, action).
- `internal/server/zz_config.go`: `client.action` (Lua actions, block actions, errors) with an
  in-process `Caller`.
- `internal/cli/do.go`: `nemo do` (classification, argument typing, session/block context, result
  printing, client action delivery). `ConnCaller` numbers requests so error messages name the same
  `control-N` as the reference.

## Key decisions (constitution check)
- Scripts run in the CLI process, as in the reference: the server never runs user scripts.
- Events for scripts come from the connection's event channel; `rex.wait`/`rex.sleep` queue events for
  handlers instead of dropping them.
- `session.attach_all` is used when the server has it, else a per-session attach (LUA-EVT-003).

## Test plan
- Unit (`internal/lua`): scripts against a fake `Caller` and an injected event channel: results,
  errors, stop, args, calls and their error text, wait/on/timers, exec and the sandbox.
- Unit (`internal/server`): `client.action` results, ctx, errors, block actions, in-process calls.
- Conformance (`spec/behavior/do-action.txtar`, `do-script.txtar`): actions and scripts in all modes.
