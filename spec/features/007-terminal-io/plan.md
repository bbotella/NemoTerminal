# 007 plan: terminal blocks and I/O

## Packages
- `internal/server/terminal.go`: `termBlock`: PTY via creack/pty, child environment, read loop into
  the VT, one writer goroutine per block (TERM-WRITE-002), wait loop, foreground watcher, kill with
  SIGHUP then SIGKILL (TERM-CLOSE-001).
- `internal/vt`: `Terminal` interface; implementation on charm.land/cvt (spike S3), vendored in
  `third_party/cvt` with a patch that records soft wraps and reflows on resize (TERM-FORMAT-003,
  TERM-RESIZE-003; closes DEV-003).
- `internal/keyenc`: key events to legacy xterm input bytes (TERM-KEY-001).
- `internal/server/procinfo*.go`: process details per OS (sysctl on macOS, /proc on Linux).

## Decisions
- PTYs do not support write deadlines on macOS, so writes go through a goroutine with a timed wait.
- Closing never blocks under `Server.mu`; close requests wait for reaping after unlocking.

## Test plan
- Unit: vt, keyenc (with fuzzing), write timeout and kill escalation regression, env precedence.
- Conformance: capture, run --wait, send/send-key scenarios against the reference.
