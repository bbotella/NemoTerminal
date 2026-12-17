# 015 tasks

- [x] T1 client.action for Lua actions and block actions (LUA-ACTION-001, LUA-ACTION-002)
- [x] T2 in-process calls, queue, invoke, time limit (LUA-ACTION-003, LUA-ACTION-004)
- [x] T3 `nemo do` classification and action path (LUA-DO-001, LUA-DO-002, LUA-DO-003)
- [x] T4 script runtime: args, results, errors, stop (LUA-SCRIPT-001, LUA-SCRIPT-002)
- [x] T5 calls, error text, layout, JSON (LUA-CALL-001, LUA-CALL-002, LUA-LAYOUT-001, LUA-JSON-001)
- [x] T6 rex.on, scope, rex.wait, rex.sleep, timers (LUA-EVT-001..003, LUA-WAIT-001, LUA-TIMER-001)
- [x] T7 rex.exec, rex.exec.start, sandbox (LUA-EXEC-001, LUA-EXEC-002, LUA-SEC-001)
- [x] T8 rex.exec.session (LUA-EXEC-003..006; closes DEV-013), from the docs: absent in Rex 1.0.1, so re-verify
  against the reference once it ships it
- [x] T9 server events for `--all` scripts (`session.attach_all`, `session_created`, `client_joined`)
- [x] T10 block handles (`rex.block(target)`, LUA-BLOCK-001..004) from the docs, and `CREATOR.METHOD` at the server
  (LUA-CALL-003, observed): handles are absent in Rex 1.0.1, so re-verify once the reference ships them
- [x] T11 concurrent config actions (LUA-ACTION-005; closes DEV-014)
