# nemo constitution

These principles override every other spec, plan and piece of code in this repository. A change that breaks
one of them needs an amendment to this file first, recorded in the changelog at the end.

## 1. Purpose
nemo is an open source terminal multiplexer server and CLI. It is **wire- and CLI-compatible with Rex**
(Superlogical), and it runs Ghostty as its first window manager. Native apps will follow later
(see `architecture.md`).

## 2. Specs come first
1. No behaviour is implemented before a spec describes it. Specs live in `spec/` and are the source of truth.
2. Every normative statement carries a **requirement ID** and uses RFC 2119 keywords (MUST, SHOULD, MAY).
   The exceptions are this file and `architecture.md`, which state principles; any rule in them that code
   must obey is given an `ARCH-*` ID there, or restated with an ID in a feature spec.
3. Every requirement is covered by at least one automated test that cites its ID, or is explicitly marked
   `manual` with a written check procedure.
4. When code and spec disagree, the spec wins, or the spec is amended first in the same change.

## 3. Compatibility, with a clear authority order
When sources conflict, they rank as follows:
1. **Behaviour of the reference Rex** (the version pinned in `validation.md`), observed black-box.
2. The Rex documentation snapshot pinned by `testdata/rex/DOCS.sha256` (fetched locally with
   `tools/fetch-rex-docs.sh`, which verifies it).
3. Our own design, for anything neither source settles. It is marked `nemo-extension` or `nemo-choice`.

Where nemo knowingly differs from Rex, the spec records it as a **deviation** with a reason.

## 4. Clean room
1. Specs are written in our own words. Rex documentation prose is never copied into `spec/` or the code.
   Short identifiers such as command names, flags, method names, field names and error codes are copied
   exactly, because compatibility needs them.
2. Rex binaries are used only as a black box: run commands, call the documented API, and observe outputs.
   They are never disassembled or decompiled. Exceptions, decided by the maintainer (2026-12-17): these
   may be read, and nothing else in a binary is:
   - the build information Go embeds in a binary, as `go version -m` prints it (the Go version, the module
     list and versions, and the build settings);
   - the printable strings in a binary, as `strings` lists them (symbol, type and library names). Text
     found this way (help, messages, any prose) counts as Rex documentation prose under §4.1: it may
     inform nemo's behaviour, and is never copied;
   - the function names in the stack traces of a reference server started for that purpose, in an
     isolated home and socket, as a sampling profiler such as macOS `sample` shows them; never a server
     someone is using.
3. The product is named **nemo**. The binary is `nemo`, and the env vars are `NEMO_*`. For compatibility,
   nemo also accepts the Rex names: a `rex` symlink, the `REX_*` env vars, and the `com.superlogical.*` block
   types. Where both a `NEMO_*` and a `REX_*` variable are set, the `NEMO_*` one wins.

## 5. Technology
1. Go (latest stable release), producing one static binary (`nemo`) that is server, CLI and attach client.
   cgo is allowed only behind an interface, and only for the terminal emulator (libghostty-vt).
2. Lua 5.1 semantics, provided by a pure-Go VM.
3. Dependencies must be permissively licensed (MIT, BSD, Apache-2.0, ISC, Unicode-3.0). Copyleft dependencies are not
   allowed.
4. nemo's license is Apache-2.0, the same as Apache Cassandra (`LICENSE`, `NOTICE`). Every dependency must be
   compatible with it, so GPL/LGPL/AGPL code is not allowed. Third-party notices go in `NOTICE` when the
   dependency's license requires them. Contributions are accepted under a DCO sign-off (`Signed-off-by`).

## 6. Architecture boundaries
1. The server is the only owner of state: PTYs, terminal state, the session tree and persistence.
2. The client logic (connection, protocol, keymap engine, actions) lives in packages that MUST NOT import
   server packages (the "May import" column in `architecture.md`, enforced as `ARCH-BOUNDARY-001`), so
   that the logic can later be compiled into native apps.
3. The per-block data stream carries raw VT bytes plus a snapshot. It is designed for native clients, not
   just for `nemo attach`.

## 7. Quality gates (every change)
- All tests pass, and every requirement touched by the change has a test.
- Differential tests against the reference Rex pass, or the difference is recorded as a deviation.
- `go vet` and the linter are clean. Parsers of untrusted input (escape sequences, the API, config) have fuzz
  targets.

## 8. Security and privacy
No telemetry, and no outbound connections unless the user configures them. Sockets default to owner-only
permissions. Remote access is opt-in.

## Changelog
- 2026-12-17: initial version.
- 2026-12-17: docs snapshot pinned by hash; foundation docs exempt from per-statement IDs (review c591681).
- 2026-12-17: license confirmed as Apache-2.0 (same as Cassandra); DCO for contributions.
