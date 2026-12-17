# Known deviations from Rex

Every intentional difference between nemo and the reference Rex is listed here. No tool reads this file:
the conformance scenarios avoid what a row describes, or mask it in the normaliser (`internal/difftest`,
as for the `nemo`/`rex` names of DEV-002), and each row names the scenarios that touch it.

Status: **open** is a difference still to be removed; **accepted** is intentional and stays (naming, nemo's
own formats, safety limits); **waiting** depends on a reference release that has the feature; **later**
belongs to a feature outside phase 0; **closed** rows are kept for history.

| ID | Status | Area | Difference | Reason | Scenario(s) |
|---|---|---|---|---|---|
| DEV-001 | open | GHOSTTY | Ghostty splits open at Ghostty's own even ratio; the session's ratios are not mirrored | Ghostty's scripting offers only relative `resize_split` actions in pixels and exposes no surface sizes, so no amount can be computed | — |
| DEV-002 | accepted | OPS | Binary, env vars and paths are named `nemo`/`NEMO_*`; the Rex names are accepted as aliases | Branding (constitution §4.3) | — |
| DEV-003 | closed | TERM | (closed: the vendored VT engine records soft wraps per line, on screen and in the scrollback, and `capture --unwrap` joins only those; a width change reflows the main screen and scrollback as the reference does, TERM-FORMAT-003, TERM-RESIZE-003) | — | capture-unwrap |
| DEV-004 | closed | EVT | (closed: `events` now writes the reference's lines for people, EVT-TEXT-001) | — | — |
| DEV-005 | accepted | DATA | Data connections with subprotocol `rex.data.terminal.v1` are refused (REJECT 0x07); nemo offers `nemo.data.terminal.v1` | The reference stream starts with a snapshot in libghostty-vt's internal format, which nemo cannot produce before it adopts libghostty-vt (phase 1) | — |
| DEV-006 | accepted | PERSIST | Saved sessions are a versioned JSON file (`servers/<sha256(endpoint)>/snapshot.json`), not the reference's SQLite database and per-block files; the two servers cannot read each other's state | The reference format is undocumented and private; nothing outside the server reads it | — |
| DEV-007 | accepted | TERM | The emulator grid is clamped to 1000×500 cells; larger sizes are still accepted, reported by `size` and given to the PTY, but `capture` shows at most that much | The VT engine allocates the whole grid (65535×65535 would need tens of GiB); the reference allocates lazily | — |
| DEV-008 | accepted | CLI | The guide printed by `skill show` / `__internal skill`, the SKILL.md stub and the session-start note are nemo's own text describing nemo's commands; the skill installs as `nemo`; `skill remove` deletes only files it wrote | Clean room (constitution §4.1) and branding (DEV-002); command, flag, state and JSON field names match | — |
| DEV-009 | closed | RESUME | (closed: not a difference in judging. The probe server ran with restore off, where the reference gives panes no token and so keeps no records; nemo now does the same (OSC7577-TOKEN-006). Probing with restore on also showed records listed newest first, `chosen` picked by closeness then recency regardless of trust and absent on other records, and only the chosen record resuming; nemo now matches (RESUME-SRV-003, RESUME-SRV-006)) | — | — |
| DEV-010 | closed | RESUME | (closed: the built-in flag tables match the reference's, RESUME-RULE-041) | — | — |
| DEV-011 | closed | CONFIG | (closed: `config check` reports the resume rules from init.lua and its JSON has `resume_rules`, `resume_rules_omitted`, `removed_settings` and `settings_incomplete`, RESUME-RULE-065) | — | — |
| DEV-012 | later | CONFIG | `client.keymap` and `actions` list block actions only for the terminal methods nemo implements | Other block kinds (fs, tunnels, onboarding) are not implemented | — |
| DEV-013 | waiting | LUA | `rex.exec.session` returns `nil` and a "not supported" message | The reference documents it but Rex 1.0.1 does not have it, so its behaviour cannot be observed yet | — |
| DEV-014 | closed | LUA | (closed: config actions run concurrently; a waiting action no longer holds up others, LUA-ACTION-005) | — | — |
| DEV-015 | accepted | CLI | Messages say `nemo` and may use nemo's own wording (target errors, the no-server message, ARGS errors); a failed `rex.exec` start reads `ARGV0: fork/exec …` instead of `posix_spawn …`. Usage lines, the usage block after usage errors (CLI-OUT-002) and exit codes match | Branding (DEV-002), clean room for messages, and Go's process API | usage-errors, multi-targets |
| DEV-016 | closed | CONFIG | (closed: the trigger is an empty action name in `rex.bind`/`rex.unbind`, or a `rex.bind` argument table with no JSON form; the reference raises a Lua error that stops the file, so the load fails and the previous keymap stays. nemo now does the same (KEY-BIND-003) and matches the `rex.unbind`/`rex.mode` argument errors (KEY-UNBIND-002, KEY-MODE-002)) | — | config-bind-raises |
| DEV-017 | closed | LUA | (closed: `--all` scripts follow the server through `session.attach_all`, EVT-ALL-001) | — | — |
| DEV-018 | accepted | CONFIG | nemo-only limits: a config that runs longer than 30 s fails to load; actions cannot call `client.action`, `server.config_reload` or `client.set_script` through `rex.call`; `string.rep` refuses results over 64 MiB | Guards against hangs, re-entrancy and memory exhaustion | — |
| DEV-019 | accepted | CONFIG | Warnings about resume settings and `rex.set` errors are worded in nemo's own words (the unknown-member warning matches). The JSON `settings` shape, the claude flag table, the flag counts and the treatment of `env` lists now match (RESUME-RULE-069) | Clean room: messages are written afresh | config-resume-rules, config-check-settings |
| DEV-020 | closed | CONFIG | (closed: `client.key` runs function bindings as the reference does (KEY-FN-001..004), and `nemo attach` matches typed keys against the keymap on the client side, with sequences, the mode stack and function bindings (KEY-MATCH-001..003, ATTACH-KEYS-001..004). As in the reference, the server keeps no key state) | — | config-key-functions |
| DEV-021 | accepted | ATTACH | `nemo attach` reads a terminal byte stream, not key events: shifted symbols are decoded with a US layout, Cmd/Super keys never arrive, and keys the outer terminal (Ghostty) binds never reach nemo | A program in a terminal only sees what the outer terminal encodes; an app client gets real key events (phase 1) | — |
| DEV-022 | accepted | EVT | `title_changed`, `desktop_notification` and `progress_report` go out at most once per 50 ms per block and kind, the latest winning, where the reference sends every one (TERM-RATE-001) | A program printing titles or progress in a loop would otherwise flood clients until they are dropped as too slow | — |
| DEV-023 | accepted | LAYOUT | `focus_history.reverse` cursor numbers are nemo's own; only their use as a position in the history matches the reference | The reference's numbering cannot be observed beyond that | layout-focus |
| DEV-024 | accepted | GHOSTTY | After `window move`, Ghostty's tab order is not changed, and tabs that the bridge rebuilds open last | Ghostty's scripting cannot reorder tabs | — |
| DEV-025 | later | CLI | `terminfo` (the reference's own terminfo entry, installed on SSH hosts) is not implemented | It serves SSH hosts, which come with the SSH transport | — |
| DEV-026 | later | TERM | The terminal methods `upload_begin`, `download_begin` and `list_dir` are not implemented | File transfer arrives with `cp` | — |
