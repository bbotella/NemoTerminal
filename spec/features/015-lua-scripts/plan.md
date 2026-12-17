# 015 plan: Lua actions and scripts

## Packages
- `internal/lua/config.go`: `Config.RunAction` (ctx, args, result, queued client actions, 30 s limit).
- `internal/lua/script.go`: `Script` runs `nemo do` scripts on one goroutine: top level, then an event
  loop over the connection's events, timers and posted callbacks (exec output). `rex.stop` and the
  timer limit cancel the state's context, which gopher-lua checks at every instruction, so `pcall`
  cannot swallow them.
- `internal/lua/exec.go`: `rex.exec`, `rex.exec.start` (process groups, SIGTERM then SIGKILL),
  lifetime frames (top level, handler, timer, action).
- `internal/lua/execsession.go`: `rex.exec.session` as a sequence of API calls (`session.new_block`
  detached, `block.method` `process`/`pwd`/`format`/`blob_read`, `block.close`), so actions and scripts
  share it; the shell-side script that applies `env` and erases what the startup files printed.
- `internal/lua/blockhandle.go`: `rex.block` handles (userdata), their methods, and handles as IDs.
- `internal/server/creator_methods.go`: `CREATOR.METHOD` dispatch for `rex.block.call` and typed handles.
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
- Unit (`internal/server`, `exec_session_test.go`): `rex.exec.session` with real `sh`, `bash` and `zsh`
  login shells and a temporary HOME whose startup files print a message of the day; the hidden
  terminal's events; `CREATOR.METHOD`; handles against a live server.
- Conformance (`spec/behavior/do-action.txtar`, `do-script.txtar`): actions and scripts in all modes.
  `lua-exec-session.txtar` and `lua-block-handle.txtar` cover features Rex 1.0.1 lacks, so they skip the
  `rex` mode (`[impl:rex] skip`) and stop before their script part outside `nemo` mode.
