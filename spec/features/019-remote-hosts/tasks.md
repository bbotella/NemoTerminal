# 019 tasks

- [x] T1 observe the reference's ssh transport with a private sshd and a logging ssh wrapper: the two ssh
  runs, the far command, the cache, a stale cache, autostart off, no program there, bad host
- [x] T2 `server start [--json]`; `server status` no longer starts a server (CLI-START-001)
- [x] T3 the `ssh://` address, the find script, the forward, the cache, the errors (SSH-ADDR-001,
  SSH-FIND-001..003, SSH-FWD-001, SSH-ERR-001); conformance fixture `sshd` and scenario `ssh-transport`
- [x] T4 the host list: `hosts.list`, `hosts.put`, `hosts.remove`, `rex.host`, `hosts_changed` (DEV-057)
- [x] T5 `nemo hosts list|add|edit|remove|check` and `-S LABEL`
- [ ] T6 `-H/--host`: blocks that run on another host's server. Waits for a reference release that has it
  (1.0.1 has neither the flag nor a `host` member)
- [x] T7a `terminfo host install/forget/ls` (TI-HOST-*)
- [x] T7b `server install` and `uninstall`, local and `ssh://` (SRV-INSTALL-*)
