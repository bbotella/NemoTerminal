# 022: onboarding blocks

Status: implemented. Source: rex-observed (Rex 1.0.1 on a scratch server, with `session.new_block`,
layouts and `block.method` called directly, and the server restarted) unless stated.

An onboarding block holds the place of a walkthrough that a graphical client draws: which step it is on.
The server keeps the step and tells clients when it changes; it draws nothing itself. nemo makes these
blocks so that a session holding one, or a client that opens one, works against nemo as against the
reference. Its own terminal UI shows such a pane as one it cannot draw (TUI-RENDER-005).

### ONBOARD-BLOCK-001: Making one
Verification: conformance
Flavor `com.superlogical.onboarding.onboarding`, creator `com.superlogical.onboarding`, label
`onboarding` unless the request gives one. `session.new_block` makes one detached and any layout can place
one (TREE-FLAVOR-001); either way its creator owns it. Its one option, `step`, a string, is the step to
start on (absent or empty: the first). Other fields of the options are ignored. A `step` that is not a
string fails with `bad_request` and the message `creating "com.superlogical.onboarding.onboarding":
decoding flavor options: ` followed by the decoding error, which names the field as `Options.step`.

### ONBOARD-BLOCK-002: No terminal
Verification: conformance
An onboarding block has no screen and no data stream: `data.connect` on one fails with `not_found` and the
message `block data provider not found: BLOCK`, whatever the subprotocol.

### ONBOARD-BLOCK-003: Kept
Verification: unit
The block, its step and its generation are saved with the session and come back after a restart, in its
window or detached as it was. Its owner leaving takes away the owner, as for any block, and keeps the
state.

### ONBOARD-METHOD-001: state
Verification: conformance
`block.method` `state` (or `com.superlogical.onboarding.state`) returns `{"generation":N,"step":S}`, where
the generation starts at 0 and `step` is left out while the walkthrough is on the first step. Its
arguments are not looked at.

### ONBOARD-METHOD-002: set_step
Verification: conformance
`set_step {"step":S}` moves the walkthrough to S (empty: the first step). If that is a change, the
generation goes up by one and a `block_event` named `step_changed` is sent to the session's clients, with
`creator_name` `com.superlogical.onboarding` and the new state as its payload (`step` left out for the
first step); the session is saved. The reply is the state after the call, so asking for the step it is
already on changes nothing and returns the same state. Without `step` the call fails with `bad_request`
`validating input: validating root: required: missing properties: ["step"]`; a `step` that is not a
string fails with `bad_request`, `decoding input: ` and the decoding error, which names the field as
`SetStepReq.step`. Other fields are ignored. Any other method is `method_not_found`
`method not found: "M"`.

## Changelog
- 2026-12-20: written from probes of Rex 1.0.1 and implemented; closes the onboarding half of DEV-052.
