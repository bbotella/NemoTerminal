# Known deviations from Rex

Every intentional difference between nemo and the reference Rex is listed here. The differential harness
reads this file and reports matching differences as `deviation` instead of `fail`.

| ID | Area | Difference | Reason | Scenario(s) |
|---|---|---|---|---|
| DEV-001 | GHOSTTY | Split ratios are mirrored only approximately in Ghostty | Ghostty's AppleScript offers only relative resize actions | — |
| DEV-002 | OPS | Binary, env vars and paths are named `nemo`/`NEMO_*`; the Rex names are accepted as aliases | Branding (constitution §4.3) | — |
| DEV-003 | TERM | `capture --unwrap` joins a row with the next when the row is full to the last column, instead of using the terminal's own soft-wrap flag | The VT engine (charm.land/cvt) does not record soft wraps; a line that ends exactly at the margin is joined wrongly | — |
| DEV-004 | EVT | `events` without `--json` writes JSON lines, not the reference's human-readable table | The table is for people; scripts use `--json`, which matches. To be closed later | — |
| DEV-005 | DATA | Data connections with subprotocol `rex.data.terminal.v1` are refused (REJECT 0x07); nemo offers `nemo.data.terminal.v1` | The reference stream starts with a snapshot in libghostty-vt's internal format, which nemo cannot produce before it adopts libghostty-vt (phase 1) | — |
| DEV-006 | PERSIST | Saved sessions are a versioned JSON file (`servers/<sha256(endpoint)>/snapshot.json`), not the reference's SQLite database and per-block files; the two servers cannot read each other's state | The reference format is undocumented and private; nothing outside the server reads it | — |
| DEV-007 | TERM | The emulator grid is clamped to 1000×500 cells; larger sizes are still accepted, reported by `size` and given to the PTY, but `capture` shows at most that much | The VT engine allocates the whole grid (65535×65535 would need tens of GiB); the reference allocates lazily | — |
| DEV-008 | CLI | The guide printed by `skill show` / `__internal skill`, the SKILL.md stub and the session-start note are nemo's own text describing nemo's commands; the skill installs as `nemo`; `skill remove` deletes only files it wrote | Clean room (constitution §4.1) and branding (DEV-002); command, flag, state and JSON field names match | — |
