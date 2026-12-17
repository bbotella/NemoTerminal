# 010 Program resume

Status: implemented. Source: rex-observed (Rex 1.0.1, isolated server) unless stated. The wire protocol is
`protocols/osc7577.md`; the trust rules are `rules.md`.

A program can report the command that brings it back. After a server restart, the chosen trusted command
of each restored block runs again in that block's shell.

## Requirements

### RESUME-SRV-001: Reports in a block
Verification: unit
Each block's program output is watched for OSC 7577 bodies, in stream order. Each body is verified against
the block's current token (OSC7577-TOKEN-004) and applied to the block's record store. For an accepted
command the server reads the reporting process (name, executable, command line, parent, directory) and asks
the resume policy for a decision. Every change emits the block event `program_resume_changed`
`{records, reason}` with reason `report` (or `clear` for a clear or a rejection). Event records leave out
`command` and `reported_command`.

### RESUME-SRV-002: Owner exit
Verification: unit
A record is removed shortly after its owner process ends (observed: within about 2 s), with
`program_resume_changed` reason `owner_exited`. Records are not removed when the owner ends because the
server is stopping, so they survive a restart (OSC7577-RECORD-007).

### RESUME-SRV-003: Listing
Verification: unit
`block.method program_resume_records` returns `{records: [...]}`. Each record has, in this order, `owner
{pid, name}`, `program`, `program_path` (only for an absolute reported program), `cwd`, `reported_at`
(RFC 3339 UTC, whole seconds), `chosen`, then for a trusted record `trusted: true` and `rule`,
`source: "detected"` for detected programs, `untrusted_reason` for an untrusted record, and `command` (plus
`reported_command` when it differs). `cwd` is the reported directory, else the reporting process's.
Records are listed newest report first (observed). Exactly one record per block is chosen: the owner
closest to the block's first process, then the newest report. Whether a record is trusted plays no part
in the choice, so an untrusted report from the block's own shell is chosen over a trusted one from its
child (observed). Only the chosen record has `chosen: true`; the others leave the field out, and so does
an untrusted detected record (observed). Untrusted records carry no `rule`.

### RESUME-SRV-004: Through the shell
Verification: unit
Source: nemo-choice. A resumed program is typed, quoted, into the block's freshly started shell, so quitting
it leaves the user in that shell (the reference also runs it as a job of the interactive shell). Shells
with POSIX quoting (bash, zsh, sh, dash, ash, ksh, mksh, oksh, pdksh, yash) and fish are supported; with
any other shell the block starts its shell only.

### RESUME-SRV-005: Detected programs
Verification: unit
When nothing reported in a block, the policy may still name its foreground program (`detect` rules); such
a record is listed with `source: "detected"` and saved when trusted.

### RESUME-SRV-006: Restart
Verification: unit
At restore, only the record that would be chosen among a block's saved records (RESUME-SRV-003, records
in flight left out) can resume, judged again by the rules in force now. When that record is not trusted,
nothing resumes even if another record is (observed). The chosen record is resumed if the server does not run as root, the record's user is the server's, its directory
still exists, and its program file resolves to an executable (an absolute path, the saved executable
when the names agree, else a `PATH` lookup); otherwise the block only starts its shell in its saved
directory. The in-flight mark is saved before the attempt (OSC7577-RESTORE-007), and the attempt consumes
the record: a resumed program that wants to come back again reports again.

### RESUME-SRV-007: Restoring before the rules are loaded
Source: nemo-choice
Verification: unit
When init.lua failed to load at start, so that no rules are in force (RESUME-RULE-031), a restored block's
saved records are neither judged nor run, and they are not lost either: they are saved again unchanged
(records in flight excepted) until the block reports new ones, so a later start with working rules can
still resume them.

