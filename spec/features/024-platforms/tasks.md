# Verification checklist

- Run the personal server under a unique runtime directory. Exercise concurrent
  launch, command output, raw input, Unicode, resize, cleanup, restoration and
  normal stop from a separate Windows process. Test both successful and refused
  named pipe operations.
- Run the SSH discovery commands against both Windows servers, check the
  terminal and data paths and verify startup and teardown. Check the
  Windows shell fallback against a private loopback SSH daemon on Unix.
- Exercise command-line quoting, policy stores, job cleanup and inherited
  handles separately from the end-to-end smoke test.
- Verify that ordinary local operation starts no networking process. Exercise
  transitions, access control, ownership changes, disable, logout and failed
  startup with injected peers. Run the transport libraries against loopback
  test services. Keep management local and reject reuse of device grants.
- Verify private storage, expiration, refusal and revocation. Test both
  ends with synthetic devices and keep all invitation data out of reports.
- Build the native audio bundle, check its identity and load it with the test
  host. Exercise both directions and their inactive, underrun and overload
  paths. Check the command-line installer against temporary directories.
- Check Windows pipe identity, server status, command submission, capture,
  resize and binary transfers with the four combinations of Nemo and
  the pinned Rex preview CLI and server on both Windows architectures.
- Start the packaged daemon from the command recorded in a temporary,
  inactive sign-in key and confirm it is reachable on the expected pipe.
- In Windows development builds with Ghostty, attach the same pane widget
  to both servers over `rex.data.terminal.v1`. Check the initial screen,
  live input, output and grid size. Repeat with the Nemo protocol against the
  portable Windows ZIP.
- On a disposable hosted Mac, install the signed bundle from the native
  archive. Verify its virtual device graph and ensure a pre-existing default
  output stays unchanged. When the host already grants input permission,
  use synthetic samples on both routes with each CLI. Repeat after reattaching.
- Verify generated archives, notices, build provenance, conformance, the race
  detector and the documented manual cases. Read tar members independently
  of the host extractor to check that macOS metadata and build-account
  attributes stay out of packages, also when cross-compiling for Linux.
