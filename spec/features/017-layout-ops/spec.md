# 017: layout operations

Status: implemented. Source: rex-observed (Rex 1.0.1, isolated server, wire traffic read with
`tools/sockproxy`) unless stated.

These operations rearrange the session tree of 006: they move focus, move and swap blocks, resize
splits, reorder windows and sessions, move a window to another session, and step back through focus
history. Every change to a session's view bumps its revision once per step listed below and emits
`session_view_changed` (TREE-REV-001); a request that changes nothing returns the current revision and
emits nothing. Results are saved like any other tree change (009).

## Focus

### LAYOUT-FOCUS-001: Focus changes
Verification: unit
Focusing block B of window W makes W the active window (emitting `active_window_changed` when it was
not), makes B W's focused block, and ends a zoom on any other block of W. `session.focus_block` and
`session.focus_window` reply `{"revision"}`. When nothing changes (the block is already focused in the
active window, or the window was active before) the revision is unchanged and no event goes out.

### LAYOUT-FOCUS-002: Focus by direction
Verification: unit
`session.focus_direction` (`direction`: `left`, `right`, `up`, `down`; optional `wrap`) works on the active
window's focused block F, with the rects of TREE-RECT-001. The candidates are the other blocks lying
wholly on that side of F (for `left`, a block whose right edge is at or left of F's left edge, and so on;
the comparison is exact, without tolerance). Among them the one whose top-left corner is nearest to F's
top-left corner wins by Euclidean distance. On a tie, prefer the layer further in front, with
floating layers above tiled panes. Within the same layer the last candidate in layout order wins,
both with and without wrap (observed). The candidates need not overlap F. With wrap and no candidate,
shift F's rect by one unit on the direction axis to the opposite side and repeat the search.
With no candidate, nothing changes.

### LAYOUT-FOCUS-003: Focus by order
Verification: unit
`session.focus_next_pane` and `session.focus_previous_pane` move the focus to the next or previous block of
the active window in layout order; `session.focus_next_window` and `session.focus_previous_window` make the
next or previous window active. At either end nothing changes, unless `wrap` is true, which continues at
the other end. Each takes `session_id` and optional `wrap`, and replies `{"revision"}`.

### LAYOUT-ZOOM-001: Zoom revisions
Verification: unit
`session.zoom_block` first activates the block's window, when the request names a `block_id` (a `window_id`
alone leaves the active window as it is), and focuses the block, when zooming out too (observed: zooming
out a block other than the focused one moves the focus to it): if either changed, that is one revision.
Changing the zoom state is a second revision. Without `zoom`, the request zooms a block that is not zoomed
and zooms out one that is, a tiled zoom counting while focus is on a floating block (TREE-LAYER-006). A request that changes
neither keeps the revision. The reply is `{"block_id","zoomed","revision"}` with the final revision.

### LAYOUT-HISTORY-001: Focus history
Verification: unit
The server keeps, per principal, a history of the places (session and block) where that principal's
requests put the focus: focusing a block or window, focus by direction or order, zooming, a new window or
split that takes the focus, and `focus_history.reverse` itself; a transfer records nothing, even with
`focus` (observed). A focus request records
its place also when that place had the focus already. Each place is in the history once: recording it again moves it to the newest end. A close, a minimize, a detach, a closed layer, a moved block that takes the focus
along, and an undone close record where the focus went, for the requester; closing a window records the
session's focus even when it stays where it was; reading a session's view
(`session.view`) or describing one of its blocks (`session.describe_block`) records that session's focus
(observed). A repeated `session.attach` returns the view without recording, and nemo's own clients refetch
the view that way, so following a session does not count as visiting it (`nemo-choice`). Each entry has a sequence number from a server-wide counter.
Before looking back, `focus_history.reverse` checks the newest entry: when its block is no longer the
focus of its session (its tab moved away, or the focus moved without being recorded), the entry is replaced
by that session's focus, which leaves its older place in the history (observed). It then looks back from the
newest entry, or from entries older than `cursor` when given, for the first entry whose block is still in a
window of its session, is not the block focused now in the newest entry's session, and passes the
filters (`session_id`, `not_session_id`, `window_id`, `not_window_id`, judged by where the block is now).
A connection attached to sessions only goes back into those sessions or the one named by `session_id`.
The found block is focused as in LAYOUT-FOCUS-001 and recorded, and the reply is
`{"reversed":true,"cursor":SEQ,"session_id","window_id","block_id"}`, where SEQ is the found entry's
sequence number, so passing it back as `cursor` keeps stepping back. Without a match the reply is
`{"reversed":false}`. The cursor numbers themselves are nemo's own (`nemo-choice`); only their use as a
position in the history is observed.

## Blocks

### LAYOUT-MOVE-001: Move a block
Verification: unit
`session.move_block` takes `block_id`, `anchor_block_id` and optional `direction` (default `horizontal`),
`side` (default `after`) and `ratio` (default 0.5, the before part's share; 0 < ratio < 1). The block
leaves its place (its sibling takes the parent split's place, and that split is removed), then the
anchor's leaf becomes a new split holding the anchor and the block, with the block on `side`. Missing
blocks, a block equal to its anchor, a ratio out of range, and unknown `direction` or `side` values are
`bad_request`; a block not in the session is `not_found`. Within one window, focus and zoom do not
change, except that moving the window's focused block makes the window active. When the block moves to
another window: the window it leaves loses a zoom on it, and if the block was focused there, focus passes
to the preceding shown block in pane order, else the following one. This search includes all
tiled panes even under a tiled zoom, then the floating layers from the back. When no other block
is shown, use the same order among hidden panes and show the chosen layer. This selection in the
source window does not add a focus visit (TREE-LAYER-004, observed).
A window left empty is closed (`window_closed`, then `active_window_changed` when it was active). If the
moved block was its window's focused block, it is focused in the new window, a zoom there on another
block ends, and the new window becomes active. The reply is `{"created_split_id",
"removed_split_id","revision"}`; `removed_split_id` is left out when no split was removed. One revision.

### LAYOUT-SWAP-001: Swap two blocks
Verification: unit
`session.swap_blocks` exchanges the places of `block_id` and `other_block_id` (they must differ). Within one
window, the zoom stays on the same block, and so does the active window's focus; an inactive window's
focus stays in its place, on the block that took it. Across windows, a window whose focused block left
focuses the block that took its place, and a zoom on a block that left ends. When the active window's
focused block moved to the other window, that window becomes active (`active_window_changed`) with that
block focused, and a zoom there on another block ends. The reply is `{"revision"}`; one revision.

### LAYOUT-RESIZE-001: Resize a split
Verification: unit
`session.resize_pane` takes `direction`, `before_block_id`, `after_block_id` and `ratio` (all required;
0 < ratio < 1). It sets the ratio of the split whose before side holds the first block and whose after
side holds the second, which must have that direction; otherwise it fails with `bad_request`, as it does
for blocks in different windows or a block given twice. The reply is `{"revision"}`.

## Windows and sessions

### LAYOUT-MOVEWIN-001: Reorder windows
Verification: unit
`session.move_window` moves `window_id` just before `before_window_id`, or to the end when that is left
out; a `before_window_id` equal to `window_id` is `bad_request`. The active window and focus do not
change, and a move to where the window already is keeps the revision. The reply is `{"revision"}`.

### LAYOUT-SESSMOVE-001: Reorder sessions
Verification: unit
`session.move` moves a session just before `before_session_id`, or to the end, in the order that
`session.list` reports. A `before_session_id` equal to `session_id` is `bad_request`. When the order
changes, the server-level event `session_moved {session_id, before_session_id?}` goes to
`session.attach_all` watchers (not to clients attached to the session), and the order is saved. The reply
is `{}`.

### LAYOUT-TRANSFER-001: Move a window to another session
Verification: unit
`session.transfer_window` moves `window_id` from `session_id` to `to_session_id` (which must differ),
before `before_window_id` or at the end. Its blocks keep running and keep their IDs, as do the window and
its layout. The source session emits `window_closed`, `active_window_changed` when it had been the active one
(the window that took its place becomes active, else the new last one, not the most recently used one as
after a close, observed; an empty payload when no window is left), `session_view_changed`, then `block_closed` for each
block. The source session stays even when it has no window left. The destination emits, per block,
`block_created` and, when the caller is attached there, `block_owner_changed {reason: "create"}` (the
caller becomes the owner); then `window_created`, `active_window_changed` when `focus` is true or it had
no active window, and `session_view_changed`. The reply is `{"revision","to_revision"}`.
Transferring the window by itself leaves the block visits for TREE-M-CLOSE-001 alone. Viewing the
destination session with that window active, or focusing its block there, updates the block's visit
to point to the destination. Moving the window back in the background does not restore its former
visit in the source session (observed). Listing the blocks or clients, inspecting a block or
reading the session help also observes the selected pane. A successful session operation can do so
even when the revision stays the same, for example assigning the same label. Attaching a client
alone leaves the order unchanged.

### LAYOUT-RESOLVE-001: Window scope
Verification: unit
`target.resolve` accepts `scope.window` for block queries: the window is found as a window query is
(ID, label, position, ID suffix), within `scope.session` when given, and block queries match only that
window's blocks; an empty query is its focused block. An unknown window fails each query with
`not_found` and `reason: "window scope: window \"W\" not found"`. A request for window targets with a
window scope is `bad_request`.

## CLI

### LAYOUT-CLI-FOCUS-001: focus
Verification: conformance
`focus TARGET|DIRECTION [-s SESSION] [-w WINDOW] [--wrap]`. `left`, `right`, `up`, `down` call
`session.focus_direction`; `next` and `prev` call `session.focus_next_pane` and
`session.focus_previous_pane`; `--wrap` sends `wrap: true`. Any other argument is resolved as a block or
window in the session (a positive number names a window by position) and focused; with `-w` it is
resolved as a block of that window. Usage errors (exit 2): no argument (`direction or target is
required`), more than one (`accepts 1 arg, received N`), `-w` with a direction word, `--wrap` with a
target. An unknown target exits 3 with `block or window target "X" not found: no block or window
matched`.

### LAYOUT-CLI-BLOCK-001: block focus, block zoom and zoom
Verification: conformance
`block focus [BLOCK] [-s] [-w]` focuses a block. `zoom` and `block zoom [BLOCK] [-b BLOCK] [-s] [-w] [--on|--off]`
toggle or set the zoom; BLOCK given both ways is a usage error. A left-out block is the caller's own
block when no session or window is named, else the focused block in scope.

### LAYOUT-CLI-MOVE-001: move and block move
Verification: conformance
`move [BLOCK] DIRECTION ANCHOR [--ratio PCT] [-s] [-w]`, with DIRECTION `right`, `left`, `above` or
`below` (horizontal after, horizontal before, vertical before, vertical after). PCT (an integer, 1 to 99,
default 50) is the moved block's share, so the request's `ratio` is PCT/100 for `left`/`above` and
1 − PCT/100 for `right`/`below`. Both blocks are resolved in one `target.resolve`. Usage errors (exit 2),
checked before connecting except the last: wrong argument count (`requires DIRECTION and ANCHOR, with
an optional BLOCK`), a bad direction word (`second-to-last argument must be a direction word: invalid
split direction "X" (want right, left, above, or below)`), PCT out of range (`ratio must be between 1 and
99`), and a block equal to its anchor (`block and anchor are the same block`).

### LAYOUT-CLI-SWAP-001: swap and block swap
Verification: conformance
`swap BLOCK OTHER [-s] [-w]` resolves both blocks in one request and calls `session.swap_blocks`.

### LAYOUT-CLI-RESIZE-001: resize
Verification: conformance
In Rex 1.0.1 `resize [BLOCK]` takes no flags and fails with `command "rex resize" is not implemented`
(exit 1); nemo does the same with its own name. Splits are resized through `session.resize_pane`.

### LAYOUT-CLI-WINFOCUS-001: window focus
Verification: conformance
`window focus [WINDOW|next|prev] [-s] [--wrap]`: `next` and `prev` call `session.focus_next_window` and
`session.focus_previous_window`; anything else is resolved as a window (empty: the default window) and
focused. `--wrap` without `next` or `prev` is a usage error.

### LAYOUT-CLI-WINMOVE-001: window move
Verification: conformance
`window move [WINDOW] (--before W | --after W | --index N | --to SESSION) [-s SESSION] [--focus]`. One of
the four placements is required and `--before`, `--after` and `--index` exclude each other; `--index` must
be positive, and `--focus` needs `--to` (usage errors). `--before` sends that window as
`before_window_id`. `--after` and `--index` read the view and send the window that follows W (skipping the
moved one), or the window at position N once the moved one is taken out, leaving `before_window_id` out
when that is past the end. Without `--to` this is `session.move_window`. With `--to`, W and N refer to the
destination session, a destination equal to the source fails (exit 1), and the request is
`session.transfer_window`, with `focus: true` for `--focus`.

### LAYOUT-CLI-SESSMOVE-001: session move
Verification: conformance
`session move [SESSION] (--before S | --after S | --index N)` places a session the same way, reading
`session.list` for `--after` and `--index`, and calls `session.move`.

## Changelog
- 2026-12-17: first version, from observation of Rex 1.0.1.
