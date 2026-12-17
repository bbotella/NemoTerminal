# 017 plan: layout operations

## Packages
- `internal/server/layout_ops.go`: the methods of this feature, merged into the dispatch table by
  `methods.go`; tree surgery (`detachLeaf`, `insertBeside`, `splitBetween`), the direction search
  (`pickDirection`, over the rects of `layoutJSON`), window scope for `target.resolve`, and the per-principal
  focus history (`layoutState` on `Server`).
- `internal/server/tree.go`: `focus_block`, `focus_window` and `zoom_block` follow LAYOUT-FOCUS-001 and
  LAYOUT-ZOOM-001 and record focus history.
- `internal/cli/layout_cmds.go`: `focus`, `zoom`, `move`, `swap`, `resize`, and the `block`, `window` and
  `session` subcommands, registered with one line each in `root.go` and `commands.go`.
- `internal/ghostty/bridge.go`: a rearranged tree rebuilds its tab (GHOSTTY-MIRROR-003).

## Test plan
- Unit: direction search against layouts observed on the reference, tree surgery, event sequences and
  replies of each method in-process, focus history stepping, window scope, persistence of the new order.
- Conformance: `layout-ops`, `layout-focus` and `layout-order`, recorded from Rex 1.0.1 and run in the
  nemo, rex and rex-cli set-ups.
