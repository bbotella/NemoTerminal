# Changelog

Each release's section is also its notes on GitHub.

## 0.1.0

The first release of nemo: a Rex-compatible terminal multiplexer server and CLI, written from a clean-room
spec and tested against Rex 1.0.1.

Binaries for macOS (Apple Silicon) and Linux (x86-64 and arm64, static) use the libghostty-vt terminal
engine. Each archive carries the binary, the licence, the notice and `THIRD_PARTY_LICENSES`, and
`SHA256SUMS` lists their checksums. See the README for installing them.

What works:

- Sessions, windows and panes in a background server, restored with their layout, working directories
  and scrollback after a restart; programs that report how to resume themselves are relaunched.
- Rex's CLI (`new`, `run`, `split`, `send`, `capture`, `wait`, `events`, `ls`, `move`, `zoom`, `kill`, ...),
  its control API (`rex.control.v1`), its Lua configuration (`init.lua`) and its environment variables.
- `nemo attach` shows a pane in the current terminal; `nemo ghostty` shows a session as Ghostty tabs and
  splits.
- The Rex Mac app (1.0.1) can use a nemo server: add it as a remote host by its socket path. Its sessions
  show in the sidebar, and you can open, type in, split and resize panes; the app owns the panes it shows.

Known differences from Rex, each with its reason, are listed in `spec/deviations.md`. The main ones:
- no SSH or remote servers;
- no host list;
- no file transfer;
- no `terminfo host`;
- `target.complete` and `client.undo_close` are missing.
