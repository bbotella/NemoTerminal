# 014 tasks

- [x] T1 `internal/ghostty`: Scripter, AppleScript generation and quoting (GHOSTTY-MIRROR-001)
- [x] T2 Bridge.Sync: build and grow from views, unit tests with a fake scripter (GHOSTTY-MIRROR-001/002)
- [x] T3 `nemo ghostty` command: attach, mirror, follow (GHOSTTY-FOLLOW-001)
- [x] T4 live check on Ghostty 1.4.0 (2026-12-17): the listing script, tabs and splits, focus and tab
     mirroring, rebuilds (`close tab` asks for no confirmation), and GHOSTTY-CLOSE-001 when a tab and the
     whole window are closed (blocks keep running; a tab comes back when its tree changes; a new window opens
     when needed). Found and fixed: Ghostty keeps a split open after its program ends (GHOSTTY-CLOSE-003), an
     attach closed by SIGHUP was kept as a lost client (ATTACH-HUP-001), and split ratios can be mirrored
     (GHOSTTY-RATIO-001, 70/30 checked live)
- [x] T5 focus mirroring (GHOSTTY-FOCUS-001). Ratios: see T7
- [x] T6 Review 4ac0351: list Ghostty's state and forget closed windows, tabs and surfaces; rebuild a tab
     on a group split; tests for GHOSTTY-CLOSE-001 and GHOSTTY-FOLLOW-001 (`nemo ghostty` against an
     in-process server with a fake Ghostty)
- [x] T7 split ratios through the server's block sizes and `resize_split` (GHOSTTY-RATIO-001), and closing
     the surfaces of closed blocks (GHOSTTY-CLOSE-003); both found in the live check (T4)
