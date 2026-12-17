# 009 plan

- `internal/persist`: the versioned JSON snapshot (`Snapshot`, `Save`, `Load`, `Discard`, `Dir`). No server
  types, so clients (`server stop --discard`) can use it.
- `internal/server/snapshot.go`: restore before Serve accepts; a debounced save loop triggered from `emit`
  (every tree change emits an event); a final save at the start of `Stop`, before blocks end.
- Directories are read outside `s.mu` (process lookups can be slow).
- CLI: `server run --restore`, `server stop --discard --state-dir`.
