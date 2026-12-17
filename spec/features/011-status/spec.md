# 011: program status in the server

Status: implemented. Source: rex-observed (Rex 1.0.1) unless stated. The protocol itself is
`protocols/osc7501.md`, implemented by `internal/osc/status`; this feature connects it to terminal blocks.

### STATUS-WIRE-001: Feeding the store
Verification: conformance
Every OSC 7501 sequence a block's program writes goes, in output order, to that block's status store.
Query sequences (`?`) are answered on the PTY with the store's reply and produce no event. A full reset
(RIS) clears the store as the protocol says.

### STATUS-EVT-001: Changed
Verification: conformance
Each report that changes a record emits `block_event program_status_changed {id, record, reason:
"report"}`. `id` is `""` for the root record. The record holds, in this order and only when set: `id`
(not for the root), `state`, `progress`, `app`, `effective_app`, `title`, `msg`, `updated_at`, `owner`.
`title` and `msg` are the decoded text. `effective_app` is the record's own `app`, else the root's.
`owner` is `{pid, name}` of the PTY's foreground process at the time of the report, or null.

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
