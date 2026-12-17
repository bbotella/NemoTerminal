# 011 plan

- `internal/server/status.go`: per-block `status.Store` (from `internal/osc/status`) plus server metadata
  (update time, owner). OSC 7501 and OSC 133 A handlers are registered on the block's VT. They run inside
  `vt.Write` under `outMu`, so they only queue work; the read loop runs it after unlocking (no lock is
  held while emitting or writing replies).
- Process exit: `ProcessExit` before `child_exited` (`waitLoop`).
- `block.method program_status` lists the records.
- Tests: the `status` conformance scenario (Rex, nemo, Rex CLI on nemo); the protocol package keeps its
  own unit tests and fuzzers.
