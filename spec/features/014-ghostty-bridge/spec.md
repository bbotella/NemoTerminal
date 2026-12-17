# 014: Ghostty bridge

Status: draft. Source: nemo-choice (Option B in `architecture.md`). macOS only: it uses Ghostty 1.4's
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
After every `session_view_changed`, the bridge re-reads the view. A new window becomes a new tab. A new
block in a known tab splits the surface of the neighbour it was split from (the last block of the
`before` side, or the first of the `after` side), towards the new block's side. Re-reading an unchanged
view issues no Ghostty commands.

### GHOSTTY-CLOSE-001: Closing
Verification: conformance
A block that closes ends its attach (EXIT), and Ghostty closes the surface because the surface command
ends (`wait after command` false). Closing a Ghostty surface only ends that attach; the block keeps
running (ARCH-ATTACH-001).

### GHOSTTY-FOLLOW-001: Lifetime
Verification: conformance
The bridge follows the session until the session is destroyed, the connection ends or it is
interrupted. `--once` mirrors the current layout and exits.

### GHOSTTY-PERM-001: Permissions
Verification: manual
The first use needs macOS Automation permission for the calling program to control Ghostty, and Ghostty
may ask to confirm scripted commands. When Ghostty cannot be scripted the bridge exits 1 with a message
naming System Settings > Privacy & Security > Automation, after `--timeout`.

## Changelog
- 2026-12-17: first draft.
