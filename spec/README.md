# nemo specifications

Start with `constitution.md` (principles), then `architecture.md` (components), `validation.md` (how
everything is proven to work) and `roadmap.md` (the order specs and code are written in).

## Layout
| Path | Holds | Format |
|---|---|---|
| `constitution.md` | Non-negotiable principles | prose |
| `architecture.md` | Components, package boundaries, phase scope | prose and diagrams |
| `validation.md` | Testing and validation strategy | prose |
| `roadmap.md` | Ordered list of feature specs and milestones | checklist |
| `protocols/` | Wire specs: OSC 7501, OSC 7577, control RPC envelope, data stream | markdown with test vectors |
| `api/` | One JSON Schema file per API method, plus `events/` | JSON Schema (draft 2020-12) |
| `cli/commands.yaml` | Declarative grammar of every command and flag | YAML |
| `behavior/` | Executable scenarios | `testscript` `.txtar` |
| `features/NNN-name/` | Per-feature `spec.md`, `plan.md`, `tasks.md` | markdown |

## Requirement IDs
Format: `AREA-TOPIC-NNN`, for example `CLI-TARGET-003` or `OSC7501-PARSE-012`. IDs are never reused; a
withdrawn requirement keeps its ID and is marked `withdrawn`.

Areas: `ARCH`, `PROTO` (control RPC), `DATA` (block stream), `OSC7501`, `OSC7577`, `CLI`, `API`, `EVT`,
`TERM` (terminal emulation), `PERSIST` (snapshot and restore), `RESUME`, `CFG` (init.lua), `LUA`, `KEY`,
`ATTACH`, `GHOSTTY` (bridge), `TUI` (full-session terminal UI), `SEC`, `OPS`.

Each requirement is written as:

```markdown
### CLI-TARGET-003 — Resolution order
Status: draft | approved | implemented | verified | withdrawn
Source: rex-observed | rex-docs | nemo-choice | nemo-extension
Verification: diff | conformance | unit | fuzz | manual

A target string MUST be resolved as, in order: full ID, label (case-insensitive), 1-based position,
then an ID suffix of at least 4 characters. An ambiguous match MUST fail with exit code 3 and change nothing.
```

## Per-feature workflow (Spec Kit style)
1. **specify**: `features/NNN-name/spec.md` holds the user-visible behaviour and requirements, with no
   implementation detail. Open questions are listed and resolved against the reference Rex.
2. **plan**: `plan.md` holds the Go packages, data structures and test plan, checked against
   `constitution.md`.
3. **tasks**: `tasks.md` holds small ordered tasks, each naming the requirement IDs it satisfies. Tests are
   written before code.
4. **implement**: tests first. Status changes follow `validation.md` §8 (the definition of done).

Shared contracts (`protocols/`, `api/`, `cli/`) are edited by features, never duplicated inside them.

**Pure-protocol features.** A feature whose whole contract lives in `protocols/` and is implemented by a
single self-contained package (for example 001-osc7501 and 002-osc7577) MAY skip `features/NNN-name/` and
its `plan.md`/`tasks.md`. The protocol file then serves as the spec, and its header names the implementing
package. The constitution check and the test-first rule still apply. Requirements in such a file that need
the server to hold (`Verification: conformance` or `diff`) are owned by, and planned in, the server feature
that integrates the package.
