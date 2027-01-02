# nemo validation strategy

Goal: every requirement in `spec/` is shown to hold by an automated check, and compatibility with Rex is
proven by running the **same scenarios against both programs**, not assumed from documentation.

## 1. The reference Rex
- **Pinned server:** Rex 1.1.0-preview.5 (842ee84a, revision 77). The companion Mac
  app has its own version. Keep 1.0.1 (fd6318a2, revision 31) as a second reference
  for users of the stable client. The identities live in testdata/rex. Never
  run a new binary under an old identity or use the preview to record old results.
- **Observed API:** the preview advertises 89 control methods and 86 block methods
  across six built-in creators. The stable binary had 82 and 25 across four.
  These numbers describe the reference, not the number of enabled backends in nemo.
  Read the live schemas before assuming a field from the documentation is available.
- Use the preview channel of the documentation for this increment. A moved channel
  produces a hash mismatch in the fetch script rather than silently updating the pin.
- **Isolation (hard rule):** tests never touch the user's own Rex server. Each test starts a private one:
  ```
  rex server run --listen unix://$T/rex.sock --state-dir $T/state \
                 --config $T/init.lua --restore=false --exit-empty
  ```
  The test environment clears `REX_*` and `NEMO_*` (in particular `REX_BLOCK`, `REX_SESSION`, `REX_SERVER`
  and `REX_CLIENT`, which are set when the tests run inside a Rex pane). It points every client at `$T`,
  and uses `/bin/sh` with a fixed `PS1`, `HOME=$T/home`, `TERM=xterm-256color` and `LANG=C.UTF-8`. The
  harness refuses to start if a target socket resolves to the user's default server socket.
- **Recording versus checking:** Rex is not available in CI. Running the suite with `-record` on a
  developer machine executes each scenario against the reference Rex and writes normalised results to
  `testdata/rex/<scenario>.golden`. CI checks nemo against those goldens. Goldens are committed and
  reviewed like code.
- **Features only the docs describe:** a scenario for a `rex-docs` requirement that the pinned Rex lacks
  cannot be recorded. It starts with `[impl:rex] skip` (the condition `[impl:NAME]` holds when `NEMO_IMPL`
  is NAME), and parts that need nemo's CLI are guarded with `[!impl:nemo] stop`.

## 2. Test layers
| # | Layer | Tool | Runs | Proves |
|---|---|---|---|---|
| L1 | Unit | `go test`, table-driven | every PR | Pure logic: parsers, target resolution, key notation, resume-flag rules, layout math |
| L2 | Fuzz | Go native fuzzing, corpus seeded from spec test vectors | PR: 30 s per target; nightly: 30 min | Parsers of untrusted input (OSC 7501/7577, RPC envelope, data frames, key notation, HuJSON) never panic, stay within memory limits, and reject what the spec rejects |
| L3 | Conformance scenarios | `testscript` `.txtar` in `spec/behavior/` | every PR | Executable behaviour against nemo: CLI output, exit codes, JSON shapes, events |
| L4 | Differential | Same `.txtar` files, run against Rex in record mode | on record; CI compares with goldens | nemo matches Rex after normalisation (§3) |
| L5 | API contract | JSON Schemas in `spec/api/` | every PR | Every nemo request and response in L3 is validated against its schema; the method set is compared with Rex's (coverage report). Request payloads are checked against `input_schema` with `additionalProperties` relaxed, because unknown request fields are ignored (PROTO-REQ-004) |
| L6 | Terminal emulation | Recorded byte streams → `capture` | every PR (nemo) and on record (Rex) | The VT state matches: the same bytes replayed into both servers give the same `capture --format text`/`vt` |
| L7 | Persistence and resilience | Go integration tests | every PR | `kill -9` then restart restores sessions, windows, blocks, labels and cwd; old snapshot formats are accepted (fixtures); newer formats are refused, never overwritten |
| L8 | Ghostty bridge (Option B) | Go tests driving Ghostty via `osascript` | local and nightly on macOS | The mirrored state, queried through Ghostty's dictionary (tabs, terminals, titles, working directory), matches the server tree; typing through `send key` reaches the block |
| L9 | Performance and soak | Go benchmarks, compared against Rex | nightly | Budgets in §6 hold; 24 h soak with 50 sessions shows bounded memory |
| L10 | Dogfooding | Daily use, agents pointed at nemo | continuous | Real workflows; problems found here become scenarios |

## 2a. Cross-testing (strongest compatibility check)
Because nemo speaks the same wire protocol (`protocols/control-rpc.md`), the programs can be mixed:
- **The `rex` CLI against a nemo server:** every L3 scenario also runs with the reference CLI pointed at
  nemo's socket. This proves that the server is compatible for real clients.
- **The `nemo` CLI against the reference Rex server:** this proves that nemo's client side is compatible.
Use `NEMO_IMPL=rex-cli` or `NEMO_IMPL=nemo-cli` respectively. Both compare with
the same goldens. Only `NEMO_IMPL=rex` can record reference output. `make conformance`
runs both directions alongside the two matching pairs. The `[refserver]` condition
identifies the reference server regardless of client.

Run the suite against an extracted build with the engine tag used to compile
the package. For example, `NEMO_IMPL=rex-cli go test -tags ghostty -count=1
./conformance -args -nemo-bin /absolute/path/to/nemo`. Without that flag the
suite builds nemo from the working tree. Each run uses test sockets and state.

## 3. Normalisation for differential comparison
The normaliser is itself specified and unit-tested. It:
- Replaces IDs (`session:`, `window:`, `block:`, `split:`, `client:`, `host:` followed by a UUID) with
  `<kind:N>`, numbered in order of first appearance, so that identity relations are still checked.
- Replaces timestamps, durations, PIDs, temporary paths (`$T`), host names and version strings with
  placeholders.
- Compares JSON structurally: key order is ignored, while array order and value types are checked.
- Leaves exit codes, error `code`, `status`, event names and event order exactly as they are.

The Unix socket scenarios check the kernel's unnamed peer address on Linux before
removing that exact platform marker from the portable layout text. A shell owner is
compared with the executable behind `/bin/sh` on Linux.

A difference that is accepted on purpose is recorded in `spec/deviations.md` (ID, reason, scenario).
A scenario then avoids the difference or masks it in the normaliser (`internal/difftest`); the row names
the scenarios concerned. No tool reads the file.

## 4. Getting the contracts out of the reference
- **API schemas:** `tools/rexschema` runs `rex api list` and `rex api describe METHOD` against the
  isolated server and writes `spec/api/<method>.json`. Each schema is then reviewed and marked phase-0,
  later or out of scope. Go types in `pkg/proto` are generated from these files, and so is nemo's own
  `help.all`/introspection output.
- **CLI grammar:** `rex <cmd> --help` output is parsed into a draft `spec/cli/commands.yaml`, which is then
  edited by hand. Golden tests compare `nemo <cmd> --help` structure (commands and flags) with it.
- **Wire format (spikes S1, S2):** `tools/sockproxy` sits between a Rex client and the isolated Rex server
  and logs frames, so the envelope and data-stream framing can be documented in `spec/protocols/`. This is
  black-box observation of the interface only, as the constitution §4 requires.

## 5. Traceability
- Tests cite requirements: Go tests use `// covers: OSC7501-PARSE-003, …`; `.txtar` files use a header line
  `# covers: CLI-TARGET-003`.
- `tools/spectrace` collects all requirement IDs in `spec/` and all citations in tests, and writes
  `spec/TRACE.md` (requirement → tests → last result).
- CI fails if a requirement marked `approved` or later has no covering test, or if a test cites an unknown
  ID.

### Running spectrace
```
go run ./tools/spectrace                    # markdown report on stdout
go run ./tools/spectrace -json              # the same report as JSON
go run ./tools/spectrace -o spec/TRACE.md   # write the trace file
go run ./tools/spectrace -check             # the CI gate
go run ./tools/spectrace -check -strict     # also fail on every uncovered requirement
```
- A requirement is a markdown heading of level 2 to 4 under `spec/` whose text starts with an ID
  (`### EVT-WAIT-001: title` or `### EVT-WAIT-001 — title`), outside fenced code blocks. Its `Status:`,
  `Source:` and `Verification:` lines follow the heading; a `Status:` line before a file's first
  requirement applies to every requirement in that file without its own.
- Citations are `// covers: ID, ID` lines in `*_test.go` files (commas or spaces; any text after the IDs is
  ignored) and `# covers: ID ID` lines in `spec/behavior/*.txtar`. `research/` and hidden directories are
  skipped.
- The report has one row per feature directory or spec file, with covered, uncovered, `manual` and
  `withdrawn` counts; those last two are not counted for coverage. It then lists cited-but-undefined IDs,
  IDs defined twice, the uncovered IDs and, per requirement, the tests that cover it.
- `-check` exits 1 if a test cites an undefined ID, if an ID is defined twice, or if a requirement with
  status `approved`, `implemented` or `verified` is uncovered. Other uncovered requirements are printed as
  warnings on stderr; `-strict` turns them into errors.

## 6. Performance budgets (initial; refined after the first Rex measurements)
| Metric | Budget |
|---|---|
| Key press → echo visible in an attached pane (local) | p99 ≤ 5 ms added by nemo |
| Throughput: `cat` of 100 MiB in a block | ≥ 80% of Rex's time on the same machine |
| Idle server with 10 blocks | ≤ 1% CPU and ≤ 120 MiB RSS plus scrollback |
| Restore after `kill -9` with 20 blocks | ≤ 1 s until the sessions are listed |

## 7. CI
- Linux amd64/arm64 and macOS arm64; `go test -race`; lint; short fuzz runs; spectrace.
- Nightly: long fuzz runs, soak, benchmarks, and L8 on a macOS machine with Ghostty (TCC automation
  permission granted once; this is a manual setup step).
- Re-recording goldens is a manual, reviewed step on a machine with the pinned Rex.

## 8. Definition of done for a requirement
`draft` → `approved` (reviewed, with its tests written and failing) → `implemented` (tests pass locally) →
`verified` (passes in CI, and either the differential golden matches or a deviation is recorded).

## 9. Platform checks

The [platform workflow](../.github/workflows/platforms.yml) runs on pushes
to `feature/platforms`. Windows x64 and ARM64 each build and extract the ZIP,
verify the executable metadata and run `TestWindowsLifecycle`. The pinned
Rex archive is used only for `TestInteropWindows`. The separate Windows x64
Ghostty job leaves its build on the disposable machine. Windows startup
coverage uses a temporary registry key, a test of the service handler and
a real child process. It does not install a boot service.

Run the additional network tests with the logging features disabled.

```sh
go test -mod=readonly -tags networktest,ts_omit_logtail,ts_omit_netlog -race -count=2 -timeout=6m ./cmd/nemo-net ./internal/mesh
```

Control, relay and TLS fixtures use temporary identities and local endpoints.
No live tailnet account or public certificate is required. On Linux,
`TestHostDaemonTraffic` checks rejection of unprivileged proxy clients.
It also covers the privileged proxy path when run as container UID 0 in a
disposable rootless container with no external network.

The standard Darwin tests build and load the HAL bundle in a test process.
Only the gated hosted runner checks installation and Core Audio reload.
Its peer opens the two named virtual devices and checks known samples in
each direction twice when permission is available. The separate physical
host acceptance procedure remains in [feature 024](features/024-platforms/spec.md).
