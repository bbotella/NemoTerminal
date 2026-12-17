# 008 plan: events and waiting

## Packages
- `internal/server`: events are emitted under `Server.mu` and queued per connection with the next `seq`
  in the same critical section as the queue append (EVT-STREAM-002).
- `internal/cli`: `events` writes payloads as compact JSON lines; `wait` and `run --wait` share
  `waitExit`, which reads `child_exited`/`block_closed` for one block.

## Test plan
- Conformance: `wait` scenario (finished program, `--for` timeout, ordinals); run in all three modes.
- Unit: seq continuity under concurrent emitters.
