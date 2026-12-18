# Decision note: libghostty-vt as nemo's terminal engine (spike S3, second round)

Status: spike done, decision pending (recommendation below). Date: 2026-12-17.
This is a decision note, not a feature spec: it adds no requirement IDs. It extends the S3 outcome in
`../architecture.md`, which chose `charm.land/cvt` for phase 0 and deferred libghostty-vt.

## Question
Should nemo's server keep its terminal state in libghostty-vt (Ghostty's terminal library, written in Zig,
with a C API) through cgo, as the reference does, instead of the patched pure-Go cvt in `third_party/cvt`?
The trigger is DEV-005: the reference's data stream (`rex.data.terminal.v1`, DATA-TERM-001) opens with a
snapshot in libghostty-vt's own binary format, which nemo cannot produce, so nemo refuses that subprotocol.

## Short answer
- It works. An adapter of about 500 lines implements the whole `vt.Terminal` interface over libghostty-vt
  behind the `ghostty` build tag. With it, `internal/server` passes, and so does the whole conformance
  suite in nemo mode. Two golden captures that the reference produced (html and vt formats) match it byte
  for byte.
- It can produce the `GHOSTSNP` snapshot, so DEV-005 could be closed (see "Closing DEV-005").
- It is faster at parsing output: 15% to 75% less server CPU on single-block workloads.
- It costs memory while output flows: about 82 MiB RSS for one busy block against 33 to 45 MiB, and up
  to eight times more with many blocks. The reference shows the same numbers. Most of it is uncompressed
  scrollback pages. Once a block goes quiet the adapter compresses them: eight quiet blocks with full
  scrollbacks then take 41 MiB of physical footprint, against 154 MiB with cvt and 43 MiB for the
  reference (see Memory).
- The price is build and supply-chain weight: a pinned Zig toolchain, cgo, a C library that can crash
  the server, and Go bindings whose author makes no API promises yet.

Recommendation: adopt it, in steps, starting as an opt-in build. Details at the end.

## What libghostty-vt is (as of 1.1.0)
- The terminal core of Ghostty: VT parser, screen, scrollback, reflow, modes, formatter (plain, VT and
  HTML), Kitty graphics, key and mouse encoders, search, selection, and a snapshot encoder and decoder.
  Its only runtime dependency is libc.
- Releases are tagged `vt-X.Y.Z`, separately from the Ghostty app. The latest is `vt-1.1.0` (commit
  `58deb5fb92503433c9da25047f9e7932b0ef1a2c`, 2026-12-10). Signed source tarballs, plus a tarball of the
  Zig packages the build needs, are published with SHA-256 sums for each release, so an offline,
  checksum-pinned build is possible.
- Versioning: semantic versioning of the C ABI from 1.0, enforced by an ABI check in upstream CI. Minor
  releases only add. The snapshot byte format is versioned on its own (envelope: the 8 bytes `GHOSTSNP`,
  then a u16 format version, currently 1) and is outside the ABI promise.
- Toolchain: each release needs one Zig minor version. 1.1.0 needs Zig 0.17.x (we used 0.17.1).
- Licence: MIT. Code linked into the library: highway (Apache-2.0 or BSD-3-Clause), simdutf (Apache-2.0
  or MIT), translate_c (MIT), uucode (MIT and Unicode-3.0), wuffs (Apache-2.0 or MIT). All are
  permissive and compatible with Apache-2.0. Unicode-3.0 is permissive too, but constitution §5.3 does
  not list it by name, so it should be recorded when the dependency is added. Binary releases must carry
  the MIT notices (`NOTICE`).
- Platforms tested upstream: Linux x86_64 and aarch64 (glibc and musl), macOS 14+, FreeBSD, Windows
  x86_64 (gnu ABI), wasm32 and others.

## What the reference uses
`go version -m` on the reference binary (it reads the build information Go embeds in every binary, as
constitution §4.2 allows; nothing is disassembled) shows
`go.mitchellh.com/libghostty v0.0.0-20261123035439-5bbe1d0d0990`: Go bindings for libghostty-vt by
Ghostty's author. They are MIT, written with cgo, link the static library through
pkg-config, and have no other Go dependencies. Their README states that the Go API is not stable yet.
That version of the bindings builds Ghostty at commit `74d1983f27eb004ef442c8353bd703eba19c93b6`, a
snapshot of `main` from before `vt-1.1.0`. The symbol and type names `strings` lists in the binary (also
allowed by §4.2) agree with these bindings: terminal, formatter, snapshot encoding and decoding,
`vt_write_until` and compression. No libghostty-vt version string is embedded.

The spike uses the newest bindings, `v0.0.0-20261210190507-cb560b30038f` (pin: Ghostty
`eab9d18bcf61cf4899616fdc6ece62db7914f26d`), against the `vt-1.1.0` release. The only header difference
between those two Ghostty commits is the version number.

## Build recipe (what the spike did)
`tools/ghostty/build-libghostty-vt.sh` (or `make ghostty`) does the following, all inside a cache
directory (default `~/.cache/nemo/ghostty`, or `NEMO_GHOSTTY_CACHE`), never in the repository or
system-wide:
1. Downloads Zig 0.17.1 for the host from ziglang.org and checks its SHA-256 (the sums of the four
   supported hosts are written in the script).
2. Downloads `libghostty-vt-1.1.0.tar.gz` and `libghostty-vt-1.1.0-deps.tar.gz` from
   `release.files.ghostty.org` and checks their SHA-256.
3. Runs `zig build --prefix <cache>/libghostty-vt-1.1.0-<target> --system <deps> -Doptimize=ReleaseFast
   -Dcpu=baseline [-Dtarget=<triple>]` with a new, empty Zig global cache.
4. Prints `PKG_CONFIG_PATH=...`. Then: `PKG_CONFIG_PATH=... go build -tags ghostty ./cmd/nemo`.

`make ghostty-test` runs the tagged unit and conformance tests. Neither target is part of `make check`.

Measured on an M-series Mac (arm64), while other jobs were loading the machine:

| Step | Result |
|---|---|
| Zig 0.17.1 tarball | 52 MiB download, 435 MiB unpacked |
| libghostty-vt sources and deps | 4.4 + 5.8 MiB download |
| Build, native (macOS arm64) | 117 s wall, 129 s user CPU, 1.1 GiB peak RSS; build tree 257 MiB |
| Outputs | `libghostty-vt.a` 12.8 MiB, `libghostty-vt.1.1.0.dylib` 2.3 MiB (debug info kept) |
| Cross build, `x86_64-linux-gnu` | 109 s; `.a` 23 MiB |
| `go build -tags ghostty ./cmd/nemo` (native) | 26 MiB binary against 21 MiB pure Go; links only libSystem, as today |
| Cross `go build` for linux/amd64, `CC="zig cc -target x86_64-linux-gnu"` | works; 43 MiB, dynamically linked to glibc |
| Same with `x86_64-linux-musl` and `-extldflags -static` | works; 44 MiB, fully static (22 MiB without the tag). Not run, as no Linux host was at hand |

So Zig serves as both the library's compiler and the C cross-compiler for cgo. Every target needs its own
library build, about two minutes each, and the results can be cached by version and target.

## The adapter
`internal/vt/ghostty.go` (`//go:build ghostty`) implements `vt.Terminal` as `ghosttyTerm`. `vt.New` now
picks the engine at build time (`engine_cvt.go` / `ghostty.go`), and `vt.Engine` names it. Default
builds are unchanged and need no cgo.

| Interface | How | State |
|---|---|---|
| Write | `VTWrite`; when OSC handlers are registered, `VTWriteUntil` stops at each OSC start and end so the raw string reaches the handler | complete |
| Replies (DA, DSR, ...) | the write-pty effect hands them to a queue that a goroutine drains, so Write never blocks (TERM-VT-001) | complete |
| Resize / Size | `Resize` (same 1000×500 clamp as DEV-007); reflow is the library's | complete; one reflow difference, below |
| Text / Format | the library's formatter in plain, VT and HTML, streamed into a writer that stops at the limit; every vt extra maps to a formatter extra | complete; small differences, below |
| SetTheme | default foreground, background, cursor and the 256-colour palette; the reference's first 16 colours are set at creation | complete |
| Modes | `Mode` for each entry of the reference's mode table; grapheme clustering (2027) turned on by default, as the reference reports it | complete |
| AltScreen, Title, bell | active-screen query, title-changed and bell effects | complete |
| Colour scheme query (CSI ? 996 n) | colour-scheme effect, answered from the theme | complete |
| ClearSequence | as the cvt engine, but the C API does not expose the scrolling region, so a region set by the program is reset rather than restored | gap |
| Snapshot (DATA-TERM-002 repaint) | VT formatter limited to the screen by a selection, plus cursor position and visibility | complete; tested by repainting into a second terminal |
| NativeSnapshot (new, optional interface) | `ghostty_snapshot_encode`: the `GHOSTSNP` format, with scrollback, modes, title, palette and parser state; continuation tracking (64 KiB) lets it work inside a sequence | complete; round trip tested; served on `rex.data.terminal.v1` |
| Scrollback compression | a goroutine compresses history once the terminal has been quiet for 1 s (and at least every 30 s while it is busy); on macOS it rebuilds the terminal from its snapshot instead, see Memory | complete |

## Test results
`go test -tags ghostty ./internal/vt/ ./internal/server/` and
`NEMO_IMPL=nemo go test -tags ghostty ./conformance/` (the suite now builds the nemo under test with the
same tag):

| Suite | Result |
|---|---|
| `internal/server` | all pass |
| conformance, nemo mode | all pass, including the reference goldens for `capture --format html`/`vt` and `clear` |
| `internal/vt` | all pass, with `-race` too (after the three gaps below were closed); `TestScrollbackBounds` and `TestFormatMatchesReference` inspect cvt's internals and skip through `asCVT` |
| `FuzzFormat`, `FuzzReflow` under the tag, 20 s each | no crash in about 3 million inputs each. Both reach their cvt-only checks after the first write or resize and then skip, so this tests that the library survives arbitrary input, not that its output is right |
| default build, `make check`, and `CGO_ENABLED=0 go build ./...` | pass, unchanged |

The spike left three `internal/vt` failures, which skipped under the tag until they were settled
(plan step 2). All three are now closed, two of them by recording the reference's behaviour in a
scenario and one by a spec change, and no test skips for a known gap any more:
1. **Closed by a spec change: the scrollback bounds** (`TestFormatWhileWriting`). libghostty-vt keeps
   history in pages and prunes the oldest page whole while a bound is passed, and the line limit it
   applies is never less than one page (about 590 rows at 80 columns, 1,170 at 40). So a 50-line limit
   keeps up to one page, and the history swings by a page around any limit: measured at 80 columns
   with a 1,000-line limit, 408 to 999 rows. Pages store every cell of a row, so the 64 MiB budget binds
   first in practice: about 96,000 rows at 80 columns, 38,600 at 200 (cvt keeps 100,000 at both). The
   reference shares this behaviour. TERM-VT-001 now states two bounds every engine keeps (100,000 rows
   and 64 MiB, rows dropped only from the oldest end) and then what each engine promises within them:
   cvt keeps exactly the line limit and guarantees the 100,000-row floor for rows under about 600 bytes;
   libghostty-vt keeps at most the line limit or one page and can hold a page fewer, and its budget
   holds fewer rows. The test now checks, on both engines, that rendering while the program writes
   never shows a torn row or a gap, and the row count each engine promises.
2. **Closed: vt extras** (`TestVTExtras`; `spec/behavior/vt-extras.txtar`, recorded against Rex 1.0.1).
   - The OSC 7 that the pwd extra writes carries a NUL before its ST. The cause is in libghostty-vt
     1.1.0: the terminal stores the directory with its C string terminator and the formatter writes it
     whole. The reference writes the same NUL. The adapter drops NUL bytes from vt output when the pwd
     extra is asked for (no other vt output can hold one), so nemo writes `OSC 7;PWD ST` on both
     engines; the scenario checks each side. An upstream report is drafted, not yet filed.
   - Charsets: the reference agrees with libghostty-vt. It re-designates each of G0 to G3 that the
     program designated since the last reset, ASCII included, and nothing else (`ESC ( 0` alone, not
     `ESC ( 0 ESC ) B`), then SO, `ESC n` or `ESC o` for GL and `ESC ~` or `ESC |` for GR. cvt now
     records which sets were designated and writes the same. Two cvt bugs came to light: SO and SI were
     never handled (upstream registered them among the C1 controls), and GR started as G0; both fixed.
3. **Closed: growing the height** (`TestReflowHeightUsesScrollback`). The reference agrees with
   libghostty-vt (`spec/behavior/resize-height.txtar`, recorded against Rex 1.0.1): growing the height
   brings rows back from the scrollback only when the cursor is on the bottom row; with the cursor
   higher up, blank rows are added at the bottom and the cursor keeps its row. cvt always pulled rows
   back, so cvt's reflow was changed to match, and TERM-RESIZE-003 and the test now say so.
4. Fixed during the spike (adapter gaps, now closed): OSC 7501 never reached its handler, because the
   library parses 7501 itself; grapheme clustering was off by default; Format built the whole output
   before checking its limit; the vt format dropped trailing blank rows. A reference golden pointed to the
   last one: the formatter keeps those rows only when trim is off.

## Benchmarks
`tools/bench -runs 3 -only out-lines,out-base64,out-color,out-longline,out-parallel,scrollback,churn`
with `nemo-go` (default build), `nemo-ghostty` (`-tags ghostty`, before idle compression was added) and the
reference. Medians of 3. The machine had a load average of about 25 from other work, so treat
differences under about 15% as noise. CPU is the server's own (`cpu_ms`).

| Workload | Server CPU ms (go / ghostty / rex) | Wall ms until quiet (go / ghostty / rex) | Peak RSS MiB (go / ghostty / rex) |
|---|---|---|---|
| out-lines (3M short lines) | 2710 / 2320 / 3280 | 2804 / 3056 / 3693 | 33 / 85 / 109 |
| out-base64 (86 MiB) | 2110 / 910 / 1310 | 2341 / 1169 / 1760 | 45 / 82 / 131 |
| out-color (SGR-heavy, 40 MiB) | 1610 / 770 / 1780 | 1740 / 1900 / 1804 | 76 / 86 / 108 |
| out-longline (4 × 4 MiB lines) | 420 / 110 / 270 | 1058 / 860 / 1391 | 40 / 83 / 108 |
| out-parallel (32 blocks) | 30610 / 41310 / 80600 | 14783 / 16511 / 19658 | 251 / 2087 / 2161 |
| scrollback (20 blocks × 500k lines) | 167180 / 130930 / 203680 | 23343 / 22026 / 26493 | 400 / 1314 / 1362 |
| churn (60 sessions × 3) | create p50 3.47 / 3.43 / 18.55 ms | — | 66 / 44 / 71 |

Reading:
- Parsing is cheaper in libghostty-vt: from 15% less CPU on short lines to 75% less on long lines. Wall
  time is mostly bound by the program producing the output. out-parallel used more CPU with ghostty in
  this run; a second run gave 87,610 ms for the same binary, so that workload is too noisy on a loaded
  machine to rank the engines.
- Memory is the cost, and the reference's numbers say it pays the same. One busy block holds about 64 MiB
  of history pages, the byte limit. cvt packs its scrollback (`third_party/cvt`, packed storage), so it
  stays at 33 to 76 MiB for one block and 400 MiB for twenty.
- Idle sessions (churn) were lighter with ghostty: 44 MiB against 66 MiB after three rounds.

### Memory and compression
Measured directly on one 80×24 terminal holding 96,000 rows of scrollback (its 64 MiB limit): 63.7 MiB
resident before `Compress(Full)` and 1.7 MiB after (1.3 MiB of it compressed), in 9 to 13 ms; 183
incremental steps do the same in about 10 ms. Reading it back as text afterwards took 25 ms. The
`GHOSTSNP` snapshot of that terminal is 6.5 MiB.

Plan step 3 added the `quiet-rss` workload to `tools/bench`: 8 blocks each print 300,000 lines of 60
characters (a full scrollback each) and go quiet; the harness samples the server when its CPU time stops
growing and again 5 s and 30 s later. Besides RSS it samples the physical footprint (macOS `top`'s MEM
column): on macOS, memory given back with `madvise(MADV_FREE_REUSABLE)` leaves the footprint at once but
stays in RSS until the system needs it, so RSS cannot show compression there. (`footprint(1)` and
`vmmap(1)` count those pages as dirty too, and are not used.)

Tuning, in the order the problems showed up:
1. The spike's loop compressed while output flowed and stopped after 64 steps until output changed the
   activity token, so most pages stayed raw. Now each terminal's token is read four times a second;
   after 1 s without a change the history is compressed in steps of one page each (the lock is taken
   per step, so output waits at most one step), until the pass completes. A busy terminal is left alone
   except for one pass every 30 s, so a program that prints a line a second does not keep its history
   raw forever. Busy CPU is unchanged (table below).
2. Reading the history (Format, NativeSnapshot) restores compressed pages without changing the activity
   token, so they stayed raw. The adapter counts those reads and treats one as activity.
3. On macOS the footprint still did not fall: the library reported 1 MiB resident per terminal while
   the server's footprint stayed at 360 to 540 MiB. The cause is outside the adapter: the library frees
   a compressed page with `madvise(MADV_FREE_REUSABLE)`, which macOS silently ignores for memory that a
   `fork(2)` has shared copy-on-write since it was written, and the server forks for every program it
   starts. Reproduced in 20 lines of C, without libghostty-vt, and in a Go test that forks while
   writing; on Linux the library uses `MADV_DONTNEED`, which frees such pages. An upstream report is
   drafted. The adapter's workaround, macOS only: a quiet terminal with at least 8 raw history pages is
   rebuilt. It is encoded as a snapshot and decoded with the decoder's compress-history option, which
   compresses each page as it is restored (fresh mappings, not yet shared with a child), and the old
   terminal is freed, which unmaps its pages. The snapshot carries the whole state (screens, history,
   modes and their defaults, colors, scrolling region, tab stops, title, directory, scrollback limits);
   only the callbacks are set again, and continuation tracking keeps its limit, so a rebuild inside an
   unfinished sequence is safe. `TestGhosttyRebuildKeepsState` checks every format, extra and callback
   across a rebuild. It takes about 35 ms per full scrollback, under the terminal's lock, and one buffer
   of about 8 MiB is reused for the snapshots.

`tools/bench -runs 3 -only quiet-rss,out-lines,out-base64`, medians of 3, macOS arm64, load average 6 to
9. "before" is the spike's adapter, "after" this one (measured in a second run with the same settings);
footprint and RSS in MiB, CPU in ms:

| quiet-rss | go (cvt) | ghostty before | ghostty after | rex |
|---|---|---|---|---|
| Footprint when output stops | 154 | 540 | 529 | 43 |
| Footprint 5 s later | 154 | 540 | 41 | 43 |
| Footprint 30 s later | 154 | 540 | 41 | 43 |
| RSS 30 s later | 166 | 553 | 560 | 573 |
| Peak RSS (`max_rss`) | 166 | 553 | 624 | 573 |
| Server CPU while quiet, 30 s | 0 | 80 | 410 | 0 |
| Server CPU for the output | 48,020 | 42,060 | 42,150 | 47,190 |

| Busy, server CPU ms (peak RSS MiB) | ghostty before | ghostty after |
|---|---|---|
| out-lines | 4,390 (87) | 4,330 (86) |
| out-base64 | 2,000 (92) | 2,010 (83) |

Reading:
- A quiet libghostty-vt block now takes less memory than a cvt one: 41 MiB for eight full scrollbacks
  (about 1 MiB each plus the server) against cvt's 154 MiB, and the same as the reference, which
  compresses before the harness's first sample. RSS stays high on macOS only because freed pages are
  counted until reused; on Linux RSS falls with the footprint.
- Busy blocks cost the same CPU as before; the quiet pass costs about 50 ms per full scrollback, once.
- The rebuild briefly holds a new terminal next to the old one, so peak RSS rises by about 70 MiB
  across the eight rebuilds; the footprint does not.
- Left open: a terminal that is read often (a client capturing it every few seconds) is rebuilt after
  each read on macOS. That costs 35 ms per read of a full scrollback, and goes away if the library frees
  pages with `mmap(MAP_FIXED)` on macOS, as it does on FreeBSD (suggested in the upstream draft).

## Closing DEV-005
Step 4 of the plan below, done on 2026-12-18. Blocks of the libghostty-vt engine now serve
`rex.data.terminal.v1` (DATA-TERM-001, DATA-TERM-004..007); blocks of the cvt engine, and every block of a
build without the tag, still refuse it with REJECT `0x07`, as before.

What was learnt from the reference's traffic (Rex 1.0.1 started isolated, probed with a client of our
own; the details are in `../protocols/data-stream.md`):
1. The first message is the snapshot alone; after it come the program's bytes and the in-band events.
   The client sends nothing the server acts on: typing and size go through `block.method write` and
   `block.method resize` on the control connection.
2. Events: `resize` (with the cell size in pixels and the block's owner) on every `resize` call, and
   `child_exited` after the program's last output, preceded by a lone CAN when that output stopped inside
   a sequence. Connections stay open after the exit.
3. An event goes in only between sequences, right after the byte that ends one; if none comes within about
   250 ms the connection is closed with 1013 (`data reconnect required`) and the client reconnects.
4. One connection per client and block (REJECT `0x02`); the client leaving closes its connections (1001),
   the block closing closes them all (4000).
5. Snapshots work inside an unfinished sequence only when the terminal keeps its bytes: the library's
   continuation tracking. The reference keeps between 60,000 and 70,000 bytes and closes with 1011 past
   that. nemo's engine now enables it with a 64 KiB limit (`NativeContinuationBytes`); without it,
   libghostty-vt refuses to encode a snapshot taken inside any sequence.

How it is built: the snapshot is taken under the same lock as the output fan-out, so no byte is lost or
repeated (as DATA-TERM-002 does). A small tracker of escape-sequence boundaries over the output, kept for
libghostty-vt blocks only, tells where an event may go (`internal/server/escstate.go`); it is independent
of the engine, so the engine needed no new interface. `vt.RestoreNativeSnapshot` decodes a snapshot into a
terminal, as a client would; the tests use it to check that a client's screen equals the server's.

Checked: `spec/behavior/data-rex-terminal.txtar` was recorded against Rex 1.0.1 and passes against nemo
built with the tag, in both the `nemo` and `rex-cli` set-ups; the reference's snapshots decode with our
libghostty-vt (format version 1, title, scrollback and screen as expected), and ours decode the same way.

Not checked: that the Rex app, the reference's only client of this subprotocol, attaches to nemo. Rex
1.0.1's CLI has no attach command (`block stream` is a stub, CLI-STUB-001), so no Rex client can be driven
from a test; the app would have to be pointed at an isolated nemo server by hand. Until that is done the
format compatibility rests on both sides using libghostty-vt's snapshot format version 1, and on the
traffic matching. The format is outside the library's ABI promise, so a library upgrade must keep the
version the reference reads (step 2 of the original plan for this section still applies). Size: a full
history is about 6.5 MiB per connection, sent once; not yet measured over SSH.

## Costs and risks
- **Toolchain:** builds of the tagged binary need Zig 0.17.x and a C toolchain (Zig provides one). Zig is
  pre-1.0, and every libghostty-vt minor release may move to a new Zig. The script pins both by checksum.
- **cgo:** builds are slower (a cached library still links about 13 MiB of objects). `go install` from the
  module proxy cannot work without the library, so releases need a build step. `-race` works on darwin and
  linux.
- **Cross-compiling:** shown above for linux/amd64 (glibc and static musl) from macOS. linux/arm64 should be the
  same recipe with `aarch64-linux-musl`. CI needs one library build per target, about 2 minutes each,
  cached by version and target, plus Zig as `CC`.
- **API stability and pinning:** the C ABI is semver-stable, but the Go bindings are not. Pin the bindings
  by pseudo-version in go.mod, and the library by release tarball and SHA-256 in the script. Bump both
  together, and only on purpose. If the Go API churns, writing our own thin cgo layer against the C header
  is a contained fallback: the adapter uses about 35 functions.
- **Crash isolation:** a fault in C (a crash, an assertion in a debug build, memory corruption) takes down
  the whole server and every session; Go's recover cannot catch it. Mitigations: ship ReleaseFast builds
  (Zig safety checks off, so a bug corrupts state instead of aborting, which is no better); fuzz the
  adapter with the existing `FuzzFormat`/`FuzzReflow` targets under the tag; and rely on persistence so a
  restart restores sessions. Running each terminal in a helper process would isolate faults, but it would
  cost a copy of every output byte and is not justified now. The reference makes the same trade.
- **Supply chain:** about 1 GiB of toolchain and build cache per machine, and two download hosts
  (ziglang.org, release.files.ghostty.org), both checked by SHA-256. The minisign signatures can be
  verified too, if minisign is available.

## Recommendation and migration plan
Adopt libghostty-vt as the engine; release builds switch to it only once the steps below are done. Decided
with the maintainer: plain source builds stay pure Go with cvt only, so `go build` and `go install` need
no C toolchain; builds with the tag carry both engines, default to libghostty-vt, and keep cvt one line of
configuration away (`terminal.engine`, CFG-SET-005).
1. (Done) Keep the `ghostty` tag and `make ghostty` / `make ghostty-test` as opt-in. Add a CI job
   that builds the library for linux/amd64 and darwin/arm64, then runs `make ghostty-test`.
2. (Done, but for filing the upstream report) Fix the gaps: report the OSC 7 NUL bug upstream (drafted,
   awaiting the maintainer's review; the adapter works around it); settle the resize case and the G1
   charset against the reference (both recorded; cvt changed to match); restate TERM-VT-001's bounds so
   that they hold for both engines (a line limit and a 64 MiB budget for all, the 100,000-row floor for
   cvt only); make the cvt-only unit tests engine-neutral where they test behaviour rather than cvt's
   bookkeeping (the long-line bound now has an engine-neutral test; `TestScrollbackBounds` and
   `TestFormatMatchesReference` stay cvt-only, as they check its byte accounting and packed rows).
3. (Done) Add a memory workload to tools/bench that samples RSS after an idle period, and tune idle
   compression until a quiet block sits near cvt's footprint: it now sits below it (Memory).
4. (Done, see "Closing DEV-005") Implement `rex.data.terminal.v1` with `NativeSnapshot` behind the tag.
   It matches the reference's traffic; attaching the Rex app to nemo is still to be tried by hand.
5. (Done) Builds with the tag carry both engines and choose with `terminal.engine` (CFG-SET-005,
   DEV-054).
6. (Done: `tools/release/build.sh`, `.github/workflows/release.yml`, `tools/licenses`) Switch release
   builds to `-tags ghostty` with static musl binaries on Linux and the Zig-cross-compiled
   library on macOS, once the steps above are done. Amend constitution §5.1 if "one static binary" needs a
   footnote for macOS, where only system libraries are linked dynamically, as today. Release archives
   carry a third-party licences file, generated at build time, with the full licence text of every
   dependency compiled in: MIT and Unicode-3.0 require their permission notice in every copy, which
   `NOTICE`'s copyright lines alone do not meet. Whether cvt is later
   removed, or stays as the engine of plain source builds, is decided after a release or two show how
   often the fallback is needed.
7. Later, the phase 1 client core can reuse the same library and bindings for its own terminal state and
   snapshot decoding (`architecture.md`, native apps).
