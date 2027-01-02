# Implementation plan

1. Keep the release tag separate. Build the Windows CLI and personal server
   around ConPTY, job objects and named pipes. Verify x64 on a Windows runner
   and run the same packaged checks on a native ARM64 Windows runner.
2. Keep the HTTP and WebSocket protocols common. Carry local or remote identity
   on the accepted connection. Keep the broker and management methods local.
3. Manage networking as optional child processes. Keep transport libraries
   and relay configuration outside the CLI hot path. Use the supported
   Tailscale libraries, existing helper pipes and a separate state directory
   for each node. Exercise a private test control server and isolated relay.
4. Build the HAL driver outside Go. The driver and its user-space adapter are
   optional macOS system components. A local host fixture checks the plugin
   interface with synthetic PCM without installing it on a developer's Mac.
5. Check published packages independently of the platform branch. Repeat
   the existing cross-client tests, then run Windows and macOS native jobs
   with read-only repository access. Do not upload keys or fixture state.
