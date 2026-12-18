# 020 tasks

- [x] T1 observe `rex cp` both ways through `sockproxy`; fs blocks through `session.new_block`; the errors
- [x] T2 fs blocks, `upload_begin`, `download_begin`, `rex.data.bytes.v1` (FS-*)
- [x] T3 `nemo cp` (CP-*); scenarios `cp` and the `LABEL:` case in `hosts-cli`
- [x] T4 observe `rex forward new -L/-R`, sockets, takeover, restarts and `forward ssh-agent` through `sockproxy`
- [x] T5 tunnel blocks: dial, listen, info, connection_requested, streams, restore (FWD-BLOCK-*, FWD-INFO-001,
  FWD-LISTEN-001, FWD-DATA-001); scenario `tunnel-blocks`
- [x] T6 `nemo forward new`, `ls`, `close` (FWD-CLI-*); scenario `forward-cli`
- [x] T7 `nemo forward open`, `share` (FWD-CLI-OPEN-*, FWD-CLI-SHARE-001); scenario `forward-open`
- [x] T8 agent tunnels and every terminal's own `SSH_AUTH_SOCK`; `nemo forward ssh-agent` (FWD-AGENT-*,
  FWD-CLI-AGENT-*); scenario `forward-agent`
