# 005 tasks

- [x] T1 `pkg/proto` envelope, IDs, error table (PROTO-REQ-001..005, TREE-ID-001)
- [x] T2 `pkg/clientcore` Dial/Call/events (PROTO-WS-001..005, PROTO-HELLO-001)
- [x] T3 listener: default path, stale/live/non-socket handling, 0600 (SRV-LISTEN-001, SRV-LISTEN-002)
- [x] T4 peer credentials and refusal of other uids (SRV-LISTEN-003)
- [x] T5 hello/welcome, revision negotiation (SRV-HS-001, PROTO-HELLO-003)
- [x] T6 dispatch, ordering, watermark, slow-client bound (SRV-HS-002, SRV-DISPATCH-001..003)
- [x] T7 server.status/version/whoami, help.all (SRV-STATUS-001, SRV-VERSION-001, SRV-WHOAMI-001, SRV-API-001)
- [x] T8 stop and exit-empty (SRV-LIFE-001, SRV-LIFE-002)
- [x] T9 unit tests and fuzzers for T3..T8
- [ ] T10 conformance scenarios for status/whoami text output
