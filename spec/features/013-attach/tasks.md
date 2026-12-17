# 013 tasks

- [x] T1 data stream wire helpers in `pkg/proto`, client in `pkg/clientcore` (DATA-HS-001..003, DATA-TERM-002)
- [x] T2 VT snapshot (`vt.Terminal.Snapshot`) (DATA-TERM-002)
- [x] T3 `nemo attach` relay, detach key, resize (ATTACH-OPEN-001, ATTACH-RELAY-001, ATTACH-DETACH-001)
- [x] T4 server: data.connect tickets, `/api/data`, snapshot+output atomically, back-pressure (DATA-TICKET-001/002, DATA-TERM-001..003)
- [x] T5 EXIT frame and keep-open (ATTACH-EXIT-001)
- [x] T6a tests: in-process data stream
- [x] T6b tests: attach through a PTY harness (internal/cli/attach_test.go)
- [x] T7 key routing: input decoder (`internal/keyenc`), client-side matcher (`internal/keymatch`), attach
  routing and keymap refresh (ATTACH-KEYS-001..004; with 012 T13, closes DEV-020)
