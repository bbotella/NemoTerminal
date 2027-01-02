# Verification tasks

- PROTO-PREVIEW-001 — compare handshakes, schemas and descriptions at revisions 31 and 77.
- TERM-BATCH-001, TERM-AREA-001 — check byte order, validation, Unicode and cell ranges.
- TREE-PREVIEW-001 — compare focus history, neighbors and close lifetime.
- SRV-DIAG-001 — check live counts, queues, optional lists and CLI formats.
- CLI-PREVIEW-001 — exercise selection, block placement, endpoints, help and completion.
- TREE-FILES-001, TREE-UI-001 — exercise files, terminal input, inspection, stream and restart.
- LUA-PREVIEW-001, LUA-TYPE-001 — check scripts, key dispatch, state and error containment.
- OPS-PREVIEW-001 — check shell validation, restore, policy and target selection.

- TREE-HOST-001 — place blocks on another server and replay session snapshots.
- CLI-OPEN-001 — use an isolated app client and check URL and loopback forwarding.
- MEDIA-BLOCK-001 — test the WAV formats, ownership and missing backends.
- PLUG-PROCESS-001 — test a subprocess fixture with real pipes, calls, events,
  restart, terminal I/O and process cleanup.

- NET-HELPER-001 — connect to a second isolated server through a test
  program, report login requirements, revoke the connection on policy change.

- TREE-HANDLER-001 — check MIME overrides, fallbacks and single-item delivery.

- TREE-DROP-001 — compare drag archives with direct downloads and exercise
  incomplete transfers, folders, mixed batches and non-file text.

- TREE-POINTER-001 — compare clicks, screen and focus changes, prompt
  paste and the image deletion sent to attached clients.

- RESUME-PATH-001 — switch PATH, delete the pinned copy, test interpreter
  options, a renamed launcher and explicit detect replacements.

- PLUG-CATALOG-001 — stress the discovery budget, plugin generation and
  process teardown with a pending stream.

- FWD-PANEL-001 — count bidirectional payloads with independent half-close,
  then test rates, history, resizing and closed connections.

- TREE-STYLE-001, LUA-STYLE-001 — exercise indexed and RGB styles,
  multi-span clipping, JSON colors, image dimensions and literal controls.

- OPS-STAGE-001 — check a failing executable, version mismatch, whitespace
  in paths, an existing launcher and successful replacement under a test HOME.

- PLUG-IDLE-001 — verify lazy materialization, late attachment, timer-only
  persistence and restoration, and measure unopened blocks.

- PLUG-MOVE-001 — transfer a plugin back and forth, invoke a method at
  once, restart it, and verify state, session and changed shortcut.

- PLUG-ACTION-001 — invoke a Lua action and a subprocess alias. Change a
  key, check the plugin notification, then restart and verify the binding.

- LUA-COMPAT-001 — exercise dates and escaped percents, new methods,
  misspellings, missing scope and a failed help query.

- PLUG-QUESTION-001 — filter by typing, switch rows, toggle choices,
  cancel, use custom text and wait past a short script budget.

- CLI-READY-001 — cover a child exiting before bind, a concurrent
  winner, context cancellation and a launch using REX_* paths alone.

- LUA-SCOPE-001 — two simultaneous sessions, one subscribed client,
  a configured action, a configured key and direct client calls before
  and after each.

- TREE-RECONNECT-001 — use a private SSH fixture, replace the control
  connection and verify the far program, size owner and cleanup.

- LUA-RETIRE-001 — reload between two lock owners, exercise a rejected
  load and use concurrent action and reload requests under the race detector.

- LUA-WIDGET-001 — check editing and scrolling, fixed and automatic
  columns, clipping, selection, global hint and row hits and menu origin.

- LUA-WHEN-001 — share one key among three methods, hide one,
  disable another with a reason, compare the live key list and menu,
  and check that the disabled key never invokes the next action.

- LUA-BOUND-001 — Exercise argument grouping, defaults, required types, and dispatch over the control connection.

- LUA-BLOCKKEY-001 — Exercise key declarations, late resolution against registered actions, override collisions, duplicates and dispatch on a non-US layout.

- TREE-OWNERKEY-001 — Check two clients with different overrides on the same live Lua block, a handover and the owner clearing the overrides.

- TERM-NU-001 — Exercise constructed commands with real Nu when installed. Retain the script fallback test and check resume quoting independently of Nu availability.

- TREE-EXIT-001 — Run three programs and make the previously focused pane and tab differ from the neighbor of the program that exits.

- TERM-LOGIN-001 — Restore the same reporting program after server restart in an isolated HOME, changing the profile between launches.

- TUI-PREVIEW-001 — Check character and physical keys, changes of focus, hidden actions and the ordinary terminal palette.

- TUI-PANEL-001 — Drive a file browser and open a viewer through the real attach event loop over each terminal protocol. Keep a nonterminal pane test.

- TUI-PROMPT-001 — Interact with an actual server action through the attach loop. Verify the picked IDs, a typed answer, cancellation and dismissal when another app wins.

- LUA-CREATOR-001 — Load a mix of visual and API-only blocks. Verify the advertised union, dispatch by flavor, the list of reserved names, and isolated declaration errors.

- PLUG-CREATE-001 — Create a block with a delayed state change, leave it unopened, and check its saved state without calling the block.

- TREE-KEYSOURCE-001 — Compare typed and raw keys, both before and after releasing a pane, with a binding carrying arguments.

- TERM-PANELMODE-001 — Read back the live keyboard flags and count the input bytes after activation. Check typed and modified events reach the block once.

- TERM-KEYNAME-001 — Compare printable, modified, physical, keypad and media key objects and terminal bytes on the legacy and extended keyboard protocols.

- LUA-WEAK-001 — Run real collection cycles on temporary and retained objects. Exercise raw access, iteration, array operations and removal of the weak metatable.

- TREE-HELP-001 — Find the row on a live screen, click it to change the browser selection, and verify an outside click only dismisses the overlay.

- TREE-TOTAL-001 — Run with a small amount of remaining capacity. Check detached blocks, an oversized multi-window request, rollback and released capacity.

- TREE-RETIRE-001 — Simulate a channel loss during a close and check both an empty group and a session shared with another client.

- TERM-DEMAND-001 — Start a separate process with materialization disabled. Confirm the resulting policy in its child without using a cloud provider. Check actual process accounting and a cgo-free Darwin build.

- TREE-NAV-001 — Exercise filtered and empty lists, mouse selection, folder and archive entries, return to a containing list, nested entries and active view controls.

- TREE-READ-001 — Cancel a delayed scan and supersede another scan. Check link targets, the untouched previous selection, special files, and required arguments.

- TREE-HOSTFILES-001 — Use separate servers for both ends. Check terminal download bytes and a browser upload, download, drop and drag.

- DATA-ISSUED-001 — Check negotiation and the nonce against ACCEPT for data.connect and transfer responses. Exercise independent roles with a preview server.

- CLI-POLICY-001 — Run status and policy scenarios in both directions. Check unmanaged,
explicit and pre-preview responses.

- SRV-UNIX-001 — Check server.whoami and layout snapshots against both servers on
Linux. Run a process through a symlink and check its owner name.

- MEDIA-SILENT-001 — Exercise short and split samples, silence between packets and a mixed
packet. Check lengths, no replacement of existing files and cleanup on error.
Use both CLI/server combinations against isolated synthetic Linux pipes.

- MEDIA-END-001 — Check normal WebSocket status after a zero-length packet and repeat
an idle recording with the reference CLI on a virtual Linux sink.

- DATA-GUEST-001, DATA-GUEST-002 — Use private sockets and a synthetic host.
  Check local and remote refusal, routing, policy changes, a second client,
  a delayed reply, direct and relayed use of a grant and cleanup on detach.
  Confirm the synthetic address stays out of stored session data.
