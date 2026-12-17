# 009 Session restore

Status: implemented. Source: rex-observed (Rex 1.0.1, isolated server, `--state-dir`) unless stated.

A server keeps its sessions across restarts. Programs do not survive a restart; the tree does.

## Requirements

### PERSIST-SAVE-001
Verification: unit
The server saves its sessions shortly after every change to the saved tree (not after client, owner or
block events) and once more when it
stops, before it ends any program. A snapshot holds, per session: ID, label, active window, creation time;
per window: ID, label, layer ID, focused and zoomed blocks, layout (split IDs, directions, ratios); per
block: ID, label, creator, flavor, terminal size and the directory of its foreground process.

### PERSIST-SAVE-002
Verification: unit
The snapshot is written atomically (write, sync, rename). Files are mode 0600 and
directories 0700.

### PERSIST-PATH-001
Verification: unit
A server's snapshot lives at `<state dir>/servers/<id>/`, where `<id>` is derived from
the server's endpoint, so servers that share a state directory keep separate snapshots and a client can
find one from the endpoint alone. (Rex also uses `servers/<64 hex>/snapshot`; nemo's file format is its
own, see DEV-006.)

### PERSIST-RESTORE-001
Verification: unit
At start the server restores every saved session with the same session, window,
split and block IDs, labels and layout, before it accepts connections. Each block starts the user's shell
in its saved directory, or in the home directory when that directory no longer exists. (Programs that
resume are feature 010.)

### PERSIST-RESTORE-002
Verification: unit
Session revisions after a restore start above any revision a client saw before
it: nemo uses `generation × 10⁹` (observed on Rex: `2000000003` after one restart).

### PERSIST-FORMAT-001
Verification: unit
The snapshot carries a format version.

### PERSIST-FORMAT-002
Verification: unit
A server that finds a snapshot with a newer format version refuses to use it and
never overwrites it; it starts empty and does not save.

### PERSIST-FORMAT-003
Verification: unit
A snapshot that cannot be read is moved aside (`snapshot.json.corrupt-<UTC time>`) and logged, so that
later saves never destroy it; the server then starts empty and saves as usual. If it cannot be moved, the
server does not save.

### PERSIST-RESTORE-003
Verification: unit
Restore skips sessions, windows and blocks whose ID is empty or already restored, so a damaged file never
creates two objects with one ID. Saved terminal sizes go through the same bounds as any resize
(TERM-RESIZE-002).

### PERSIST-RESTORE-004: Sessions without windows and detached blocks
Verification: unit
A session without windows is saved and restored like any other (TREE-EMPTY-001), with no active window.
A session's detached blocks (TREE-DETACHED-001) are saved with their ID, label, creator, flavor, size and
directory, and restored as detached blocks running the user's shell, as placed blocks are (observed on
the reference with restore on).

### PERSIST-OFF-001
Verification: unit
`server run --restore=false` restores nothing and saves nothing; the saved sessions
stay for the next normal start.

### PERSIST-DISCARD-001
Verification: unit
`server stop --discard [--state-dir DIR]` deletes the saved sessions once the
server has stopped, or at once when no server runs. If the stop is refused, or the server still answers
after the stop, nothing is deleted and the command fails.


## Not saved

Screen contents and scrollback are not saved (Rex 1.0.1 starts restored panes with a fresh shell and an empty
screen as well). Environment, shell history and modes are not saved.

### PERSIST-RESTORE-005: Hidden command terminals
Verification: unit
Source: nemo-choice
A detached block created with the `ephemeral` option (TREE-DETACHED-003), such as the terminal
`rex.exec.session` runs a command in (LUA-EXEC-005), lives for one task only. It MUST be left out of
snapshots, so that after a crash it does not come back as a stray shell. Only the option decides: a block
that merely carries the label `exec.session` is saved and restored like any other, and a marked block
stays out of snapshots after it is renamed.
