# 012 tasks

- [x] T1 key notation parser (KEY-NOTATION-001, KEY-SEQ-001, KEY-MODE-001)
- [x] T2 sandboxed state, `rex`/`nemo` globals, require, diagnostics (CFG-LOAD-001, CFG-LOAD-002)
- [x] T3 load-time availability rules (CFG-LOAD-003, CFG-LOAD-004)
- [x] T4 bind/unbind/mode/bindings/modes (KEY-BIND-001, KEY-BIND-002, KEY-UNBIND-001, KEY-INTRO-001)
- [x] T5 rex.action and argument schemas (CFG-ACTION-001, CFG-ACTION-002)
- [x] T6 rex.set (CFG-SET-001; resume rule validation is 010)
- [x] T7 server config state, reload, keymap_changed, status (CFG-FILE-001, CFG-RELOAD-001, CFG-RELOAD-002, CFG-STATUS-001)
- [x] T8 client.keymap with merge and warnings (CFG-KEYMAP-001..003, KEY-SEQ-002)
- [x] T9 client.perform, client.set_script (CFG-PERFORM-001, CFG-SCRIPT-001)
- [x] T10 CLI: config check/reload, keymap, actions (CFG-CLI-001..004)
- [x] T11 conformance scenario `config-keymap`
- [x] T12 resume rule report in `config check` (with 010; closes DEV-011); conformance scenario `config-resume-rules`
- [x] T13 key matching: `client.key` runs function bindings (KEY-FN-001..004); client-side sequences and
  mode stack (KEY-MATCH-001..003) used by `nemo attach` (013 ATTACH-KEYS-*); closes DEV-020; conformance
  scenario `config-key-functions`
- [x] T14 fuzz target for the key parser and config loading (constitution §7)
- [x] T15 the `rex.bind`/`rex.unbind` mistakes that stop the file, and `rex.unbind`/`rex.mode` argument
  errors (KEY-BIND-003, KEY-UNBIND-002, KEY-MODE-002); closes DEV-016; conformance scenario
  `config-bind-raises`
- [x] T16 client.perform to a client and client.reply: declared actions, the per-client line, timeouts,
  client_performed (CFG-PERFORM-001 .. 004); closes client.reply in DEV-059; conformance scenario
  `client-perform`
