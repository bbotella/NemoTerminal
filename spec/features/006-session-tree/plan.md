# 006 plan: session tree

## Packages
- `internal/server/model.go`: `Session`, `Window`, `Node` (leaf or split), `Block`; wire views built as
  ordered structs so key order matches the reference.
- `internal/server/tree.go`: creation, splitting, focus, zoom, labels, close and destroy, each emitting
  the reference event sequence and bumping the revision once per change (TREE-REV-001).
- `internal/server/io.go`: `target.resolve` (full ID, label, window ordinal, ID suffix of at least 4
  characters; a block ID also names its session).
- `internal/server/names.go`: generated session labels (nemo's own word lists).

## Test plan
- Conformance scenarios in `spec/behavior` run against Rex, nemo, and the Rex CLI on the nemo server;
  goldens recorded from the reference (`session-lifecycle`, `window-run`, `wait`).
- Unit tests for resolve and event sequences, in-process.
