# 013: nemo attach

Status: implemented. Source: nemo-choice (Rex 1.0.1 has no attach command; its apps play this role).

`nemo attach` shows one block in the terminal it runs in. It is the unit of Option B: the Ghostty bridge
(014) runs one attach per Ghostty split.

### ATTACH-OPEN-001: Opening
Verification: conformance
`nemo attach [-s SESSION] [-b BLOCK]` resolves the block as the other block commands do, attaches to the
session, gets a ticket and opens a `nemo.data.terminal.v1` data connection (DATA-HS-001). It then puts its
own terminal in raw mode, sends its size (RESIZE) and paints the SNAPSHOT.

### ATTACH-RELAY-001: Relay
Verification: conformance
OUTPUT bytes are written to the terminal unchanged and in order. Bytes typed are sent as INPUT unchanged,
so the program sees exactly what the outer terminal encodes (keys, paste, mouse). A window size change
(SIGWINCH) sends RESIZE.

### ATTACH-DETACH-001: Detaching
Verification: conformance
Ctrl-] (0x1d) detaches: bytes typed before it in the same read are still sent; the terminal mode is
restored; attach exits 0. End of input, a lost connection and SIGHUP also end attach. The block keeps
running in every case (ARCH-ATTACH-001).

### ATTACH-EXIT-001: Program exit
Verification: conformance
When the program exits, the server sends EXIT; attach restores the terminal and exits with the
program's status (0, or N with `Error: exit status N`). A block that stays open after its program ends
(`--keep-open`) sends EXIT too.

### ATTACH-SIZE-001: Size ownership
Verification: unit
The most recent RESIZE from any attached data connection sets the block's size. Phase 0 has no
smallest-client rule; the Ghostty bridge gives each block one attach.

## Changelog
- 2026-12-17: first draft.
