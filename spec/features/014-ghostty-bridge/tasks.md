# 014 tasks

- [x] T1 `internal/ghostty`: Scripter, AppleScript generation and quoting (GHOSTTY-MIRROR-001)
- [x] T2 Bridge.Sync: build and grow from views, unit tests with a fake scripter (GHOSTTY-MIRROR-001/002)
- [x] T3 `nemo ghostty` command: attach, mirror, follow (GHOSTTY-FOLLOW-001)
- [ ] T4 live check on Ghostty 1.4 (blocked: needs the user's approval of the Ghostty/Automation prompt). Also check
     that the listing script works, that `close tab` on a rebuild does not ask for confirmation, and that
     the CLOSE-001 behaviour holds when the user closes a split, a tab and the window
- [x] T5 focus mirroring (GHOSTTY-FOCUS-001). Ratios are not approximated: Ghostty gives scripts no
     surface sizes, so a `resize_split` amount cannot be computed (DEV-001)
- [x] T6 Review 4ac0351: list Ghostty's state and forget closed windows, tabs and surfaces; rebuild a tab
     on a group split; tests for GHOSTTY-CLOSE-001 and GHOSTTY-FOLLOW-001 (`nemo ghostty` against an
     in-process server with a fake Ghostty)
