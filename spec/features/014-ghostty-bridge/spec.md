# 014: Ghostty bridge

Status: implemented. Source: nemo-choice (Option B in `architecture.md`). macOS only: it uses Ghostty 1.4's
AppleScript dictionary (windows, tabs, `split` with a surface configuration, `focus`, `select tab`).

`nemo ghostty -s SESSION` makes Ghostty the window manager of a session. The server stays the source of
truth; Ghostty only shows it. Every Ghostty surface runs `nemo attach` for one block (013).

### GHOSTTY-MIRROR-001: Initial layout
Verification: unit
The bridge attaches to the session and opens one Ghostty window. Each session window becomes a tab, in
order. In each tab the tiled layout is rebuilt from the split tree: a split node splits the surface
holding its `before` subtree, `right` for `horizontal` and `down` for `vertical`, and the new surface shows
the first block of `after`. Ratios are not reproduced exactly (DEV-001). The active window becomes the
selected tab.

### GHOSTTY-MIRROR-002: Growing
Verification: unit
After every `session_view_changed`, the bridge re-reads the view. It only acts on session windows whose
split tree changed since it last mirrored them; a change of ratios alone does not count. A new window
becomes a new tab. In a known tab, every new subtree whose sibling is a single shown block is added by
splitting that block's surface towards the new subtree's side, and the subtree is then built as in
GHOSTTY-MIRROR-001. Ghostty can only split one surface, not a group of them, so when a new subtree's
sibling is itself a split (for example a block split off to the right of a stacked pair), the bridge
opens a new tab with the whole tree and then closes the old tab; the rebuilt tab ends up last in the tab
bar. Re-reading an unchanged view issues no Ghostty commands.

### GHOSTTY-MIRROR-003: Rearranging
Verification: unit
Ghostty cannot move a surface, so when the blocks a tab shows are rearranged (a block moved or swapped
within the window, 017), or one of them now belongs to another session window, the bridge rebuilds the tab
as in GHOSTTY-MIRROR-002, and the tab ends up last. A block that came from another window gets a new
surface in its new tab; its old surface closes with the old tab. Blocks that closed and new blocks do not
count as a rearrangement. What is not mirrored: the order of tabs after `session.move_window` (Ghostty has
no command to move a tab) and split ratios (DEV-001). A session window moved to another session is
handled by GHOSTTY-CLOSE-002.

### GHOSTTY-FOCUS-001: Focus
Verification: unit
When the session's active window changes, the bridge selects its tab. When the active window's focused
block changes, or after the bridge rebuilt or grew a tab or selected one, it focuses that block's surface.
Focus changes made in Ghostty are not sent back to the session.

### GHOSTTY-CLOSE-001: Closing
Verification: conformance
A block that closes ends its attach (EXIT); the bridge then closes its surface (GHOSTTY-CLOSE-003). The bridge forgets blocks and windows that are no longer in the view.
Closing a Ghostty surface, tab or window only ends those attaches; the blocks keep running
(ARCH-ATTACH-001). Before it changes anything in Ghostty, the bridge lists Ghostty's windows, tabs and
terminals and forgets those that are gone. A block or session window whose surface or tab the user closed
is shown again the next time the split tree of its session window changes, or when `nemo ghostty` starts
again; until then it stays hidden. When the bridge's Ghostty window is gone, the next tab it needs opens a
new window.

### GHOSTTY-CLOSE-002: Windows that leave the view
Verification: unit
When a session window leaves the view, closed or moved to another session (`session.transfer_window`),
the bridge closes its tab, which closes its surfaces and ends their attaches; the blocks of a moved window
keep running, and the bridge of the destination session shows the window as a new tab. When that was the
last tab, Ghostty closes the window too, and the next tab the bridge needs opens a new one.

### GHOSTTY-CLOSE-003: Surfaces of closed blocks
Verification: unit, live (014 T4)
Ghostty 1.4 keeps a split surface open after its command ends, even with `wait after command` off (seen
in the live check). When a block leaves the view and its session window stays, the bridge MUST close the
block's surface once that surface's program has ended (its `pid` is 0). A surface still running is tried
again for a short while (10 tries, 100 ms apart) and then left open: the bridge never closes a surface
whose program runs, so Ghostty never asks the user to confirm.

### GHOSTTY-RATIO-001: Split ratios
Verification: unit, live (014 T4)
Ghostty opens every split at half and its scripting reports no surface sizes, but each surface's attach
reports its size to the server (terminal method `size`, with the cell size in pixels), and Ghostty's
`resize_split` action moves the divider of a surface's nearest split of that orientation (both seen in the
live check). After the bridge builds or grows a tab, it MUST measure the tab's blocks once their sizes
settle and, going down the tree, move each divider whose before side is more than one cell away from
`ratio` of the split's extent, running `resize_split` on a surface whose nearest split of that orientation
is that split. A split whose two sides are both splits of its own orientation has no such surface and
keeps Ghostty's ratio. The splits of one depth lie in separate subtrees, so their dividers move from one
reading, and the sizes settle once per depth, not once per divider. This is best effort: when a size cannot
be read (a block closed meanwhile), or the whole pass takes more than 3 s (sizes that never settle), the
remaining ratios wait for the next change of the tree.

### GHOSTTY-FOLLOW-001: Lifetime
Verification: conformance
The bridge follows the session until the session is destroyed or it is interrupted, and then exits 0; a
dropped connection does not end it (GHOSTTY-FOLLOW-002). A destroyed session can report view changes
before it reports its destruction; when re-reading the view finds no such session, the bridge exits as if
the session had been destroyed. `--once` mirrors the current layout and exits.

### GHOSTTY-FOLLOW-002: A dropped connection
Verification: unit
When its connection drops, the bridge says on standard error that it is reconnecting and connects again
with its reconnect token (SRV-CLIENT-005), through the same session follower as the terminal UI
(TUI-OPEN-003): it attaches again, reads the view and mirrors it, and says that it is back. Ghostty's
tabs and splits stay as they were meanwhile; each surface's own `nemo attach -b` copes with the drop on
its own (ATTACH-*). It keeps retrying, waiting longer each time up to 10 seconds, until it is back, the
session turns out to be gone, or it is interrupted.

### GHOSTTY-PERM-001: Permissions
Verification: manual
The first use needs macOS Automation permission for the calling program to control Ghostty, and Ghostty
may ask to confirm scripted commands. When Ghostty cannot be scripted the bridge exits 1 with a message
naming System Settings > Privacy & Security > Automation, after `--timeout`.

## Changelog
- 2026-12-17: first draft.
- 2026-12-17: review 4ac0351: only changed trees are mirrored; group splits rebuild the tab; closing in
  Ghostty detaches until the session window's tree changes.
- 2026-12-17: GHOSTTY-MIRROR-003: moved and swapped blocks rebuild their tabs.
