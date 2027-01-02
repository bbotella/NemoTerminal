# Implementation plan

* Extract the public interface from the pinned CLI in isolation with tools/rexschema.
  Store only structure, not the upstream help text.
* Handle revision negotiation in pkg/proto and internal/server. Keep per-client
  presentation separate from shared session state. Exercise the old and new CLI.
* Adapt internal/cli, pkg/clientcore and scripts without importing server code in
  the client. Queue composite input through the existing single PTY writer.
* Put file/UI state next to the block, share the terminal abstraction with native
  streams and expose the same actions through control calls and key bindings.
* Use existing Lua hosts and configuration reloads. Keep all handlers bounded.
* Compare scripted scenarios on private sockets. Run pure Go and Ghostty checks
  including the race detector. Record unsupported platform-specific work explicitly.
