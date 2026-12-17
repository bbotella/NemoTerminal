# 011: program status in the server

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated. The protocol itself is
`protocols/osc7501.md`, implemented by `internal/osc/status`; this feature connects it to terminal blocks.

### STATUS-WIRE-001: Feeding the store
Verification: conformance
Every OSC 7501 sequence a block's program writes goes, in output order, to that block's status store.
Query sequences (`?`) are answered on the PTY with the store's reply, using the query's own terminator, and
produce no event; the reply never blocks reading the block's output (it is dropped when the program's input
is backed up). A full reset (RIS, `ESC c`) clears the store and emits `program_status_removed` with reason
`reset` (observed). OSC 133 A (prompt start) ends working and blocked records with reason `prompt`. Sequences are
handled in the order the program wrote them, and reports read after the program's exit was handled are
dropped. Sequences are framed as the reference's emulator frames them (observed): C0 controls inside an
OSC string, other than BEL, ESC, CAN and SUB, are dropped from it; CAN and SUB abandon it; and ESC ends it
with the ST terminator whatever byte follows, that byte starting a new escape sequence.

### STATUS-EVT-001: Changed
Verification: conformance
Each report that changes a record emits `block_event program_status_changed {id, record, reason:
"report"}`. `id` is `""` for the root record. The record holds, in this order and only when set: `id`
(not for the root), `state`, `progress`, `app`, `effective_app`, `title`, `msg`, `updated_at`, `owner`.
`title` and `msg` are the decoded text. `effective_app` is the record's own `app`, else that of its nearest ancestor with one
(OSC7501-RECORD-004; observed: `us-east/a/b` inherits `k8s` from `us-east/a`, not `deploy` from the root).
`owner` is `{pid, name}` of the PTY's foreground process at the time of the report. It is left out when there was none, and dropped when that process is gone within 100 ms of the report (a program that reports and exits at once leaves no owner); otherwise it stays, also after the process exits (observed: both outcomes; the 100 ms window is nemo's, DEV-049). The check looks up the pid again, so a pid reused within the window keeps the owner.

### STATUS-EVT-002: Removed
Verification: conformance
When the block's program exits, records the protocol removes on exit (those not in a final state) go
in one `program_status_removed {ids, reason: "child_exited"}`, emitted before `child_exited`. Other
removals use the store's reason names.

### STATUS-METHOD-001: program_status
Verification: conformance
`block.method program_status` returns `{records: [...]}` with the records as in STATUS-EVT-001, ordered
as the store orders them.

## Changelog
- 2026-12-17: first draft from the reference events.
