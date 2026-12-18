# 018 tasks

- [x] T1 observe the reference with a throwaway `HOME`: files written by setup and remove, status text and
  JSON, the TERM a server gives panes (entry, guard, `REX_TERM`, no ssh), when the choice is made
- [x] T2 write nemo's own `xterm-rex` source from what the VT engine and key encoder do, and test every
  capability against them and against `tput` (TI-ENTRY-001, TI-ENTRY-002)
- [x] T3 entry search and the TERM rule, decided once at server start (TI-FIND-001, TI-PICK-001,
  TI-PICK-002); `REX_TERM`/`NEMO_TERM` reach panes (TI-PICK-003); amend TERM-ENV-001
- [x] T4 the guard file, the hosts file and the `ssh -G` probe (TI-GUARD-001..003)
- [x] T5 `terminfo setup` with tic, both directory layouts, the Include line, the check, `--dry-run`,
  `--entry-only`, `--json` (TI-SETUP-001..004)
- [x] T6 `terminfo remove`, `status` (text and JSON), `show`, the command tree (TI-REMOVE-001,
  TI-STATUS-001, TI-STATUS-002, TI-SHOW-001, TI-CLI-001)
- [x] T7 conformance scenario `terminfo-setup`, run in all three modes
- [x] T10 review a0dba21: mark nemo's build (TI-ENTRY-003); keep another program's `xterm-rex` unless
  `--force`, saving it as `FILE.orig` for remove (TI-SETUP-005, TI-REMOVE-002); panes get
  `xterm-256color` while it is installed (TI-PICK-004); 2 s limit on ssh runs (TI-GUARD-004)
- [ ] T8 `terminfo host install/forget/ls` (done in 019, TI-HOST-*) and the `--system` variants (DEV-025)
- [ ] T9 `TERM_PROGRAM`/`TERM_PROGRAM_VERSION`, which the reference sets in every pane (observed:
  `rex`/`1.0.1`) and nemo does not yet set: needs a decision on the value (TERM-ENV-001)
