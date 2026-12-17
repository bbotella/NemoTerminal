# 016: agent skill and environment variables

Status: implemented. Source: rex-observed (Rex 1.0.1, `rex skill …` run with a throwaway `HOME`) unless stated.

`nemo skill` prepares coding agents to drive nemo. Each agent gets two things: a **skill**, a small file
that sends the agent to the guide built into the installed `nemo`, and, where the agent supports it, a
**hook** that, when an agent session begins, informs the agent which nemo pane it is in. The skill is named
`nemo` and every installed file runs `nemo` (DEV-002); the reference installs `rex`. The guide text is
nemo's own and describes nemo's commands, so it is not compared with the reference (DEV-006, proposed).

## Agents and locations

### CLI-SKILL-001: Known agents
Verification: unit
nemo knows four agents, named on the command line by their ID:

| ID | Name | Config directory | Skill directory (account) | Hook file (account) |
|---|---|---|---|---|
| `claude` | Claude Code | `$CLAUDE_CONFIG_DIR`, else `~/.claude` | `CONFIG/skills/nemo` | `CONFIG/settings.json` |
| `codex` | Codex | `$CODEX_HOME`, else `~/.codex` | `~/.agents/skills/nemo` | `CONFIG/hooks.json` |
| `opencode` | OpenCode | `$XDG_CONFIG_HOME/opencode`, else `~/.config/opencode` | `~/.agents/skills/nemo` | none |
| `pi` | Pi | `~/.pi/agent` | `~/.agents/skills/nemo` | none |

Agents that share a skill directory share one copy. The Antigravity agent (`agy`) appears in the docs but
not in Rex 1.0.1, so it is `rex-docs-unreleased` and not supported.

### CLI-SKILL-002: Detection
Verification: unit
An agent is *found* when its config directory exists or its program (`claude`, `codex`, `opencode`,
`pi`) is on `PATH`. Detection only reads; it never creates directories. In project scope
(CLI-SKILL-013) no agent is reported as found.

## Installed files

### CLI-SKILL-003: The skill file
Verification: unit
The skill is a directory holding one `SKILL.md`: YAML front matter with `name: nemo`, a description and
`metadata.nemo-stub`, then an HTML comment saying it was installed by `nemo skill setup`, then a short
instruction to run `nemo __internal skill` (with `--feature-session-naming=false` when session naming is
off) and follow what it prints. The file holds no guide text of its own, so upgrading nemo updates the
guide without a new setup. nemo recognises its own files by the front-matter key or the comment.

### CLI-SKILL-004: Item states
Verification: unit
Each skill and hook is in exactly one state: `current` (installed by nemo and identical to what this
version writes, for either session-naming choice), `outdated` (installed by nemo but different: older or
edited), `missing`, `foreign` (a `nemo` skill that nemo did not write), `unreadable` (it cannot be read,
or a hook file is not a JSON object with the expected shape) or `unsupported` (the agent has no way to hold the
item in this scope). A hook is nemo's when its `command` runs `nemo __internal session-start`.

### CLI-SKILL-005: `skill status`
Verification: unit
`nemo skill status [--project] [--json]` changes nothing. The text form lists each agent as
`NAME (found)` or `NAME (not found)` followed by one line per item, `  KIND  STATE  PATH` with the kind
padded to 5 and the state to 11 columns and paths under the home directory shortened to `~`. Agents are
separated by a blank line. When a found agent has a `missing` or `outdated` item, a blank line and a
hint to run `nemo skill setup` follow. Exit status is 0.

## Setting up

### CLI-SKILL-006: Which agents setup acts on
Verification: unit
`nemo skill setup` acts on the found agents, or only on those named with `--agent` (repeatable, found or
not). When no agent is found and none is named, it writes only the shared skill directory
(`~/.agents/skills/nemo`, listed for Codex, OpenCode and Pi) and no hooks. An unknown agent ID is a usage
error (exit 2).

### CLI-SKILL-007: Changes and idempotence
Verification: unit
For each skill directory, then each agent's hook, setup reports one change: `created` (was missing),
`updated` (was outdated or had the other session-naming choice), `unchanged` (already current),
`replaced` (foreign, with `--force`), `conflict` (foreign, without `--force`), `skipped` (the agent has no
hook here, with a reason) or `failed` (with a reason). Each step is printed as the agent names joined by
`, ` and an item line, steps separated by blank lines. Running setup twice in a row reports only
`unchanged` and `skipped` the second time. After a successful, non-dry run it prints a blank line and a
reminder that a fresh agent session must be opened inside
nemo. When a Codex hook was created or updated, it also
says that Codex asks the user to approve new hooks.

### CLI-SKILL-008: Foreign skills
Verification: unit
A foreign `nemo` skill is never changed or removed unless `setup --force` is given. Without it setup
reports `conflict`, names the path with a note about `--force`, does not print the reminder, and exits 1
with `could not finish for NAMES`.

### CLI-SKILL-009: Merging hooks
Verification: unit
The hook is a `SessionStart` entry `{"hooks":[{"type":"command","command":…,"timeout":5}]}` (Codex's
handler also has a `statusMessage`) whose command is
`/bin/sh -c 'nemo __internal session-start --agent ID [--feature-session-naming=false] 2>/dev/null || true'`.
Setup adds it as a new group, or replaces nemo's handler where it already is. Every other key, hook and
value of the file, and the order of keys, are kept; the file is written with two-space indentation, no
HTML escaping, and its existing permissions. A file that does not exist is created with mode 0600 (settings
may hold secrets). A symlinked file is written through the link, never replaced by a regular file, and
the write goes through a uniquely named temporary file and a rename.

### CLI-SKILL-010: Session naming
Verification: unit
`--session-naming` makes the guide ask the agent to label its session after its task, and
`--session-naming=false` turns that off, for every item setup writes. Without the flag, each installed
item keeps the choice it has, and a new item takes the choice of the installed items when they all
agree, or off otherwise. A first setup therefore leaves it off. `status --json` reports an agent's choice
as `session_naming` when its skill is installed.

## Removing

### CLI-SKILL-011: `skill remove`
Verification: unit
`nemo skill remove [--agent ID]… [--project] [--dry-run] [--json]` acts on every known agent, found or
not, or on the named ones. It removes nemo's skill from each skill directory and from older directories
the agent also reads (`CONFIG/skills/nemo` for Codex, OpenCode and Pi), and nemo's hook handler from each
hook file, dropping groups, the `SessionStart` list and the `hooks` object when they become empty. Changes
are `removed`, `absent`, `kept` (foreign), `skipped` or `failed`; the text form omits `absent` steps, and
prints that nothing is installed when no other step remains. Foreign skills and other files in a skill
directory are kept (nemo-choice: the reference removes the directory).

### CLI-SKILL-012: Dry run
Verification: unit
With `--dry-run`, setup and remove print `Dry run: nothing was changed. This is what would happen.`,
then the same steps they would take, and change nothing. No reminder is printed.

### CLI-SKILL-013: Project scope
Verification: unit
With `--project`, status, setup and remove apply to the repository at hand rather than to the account. The
repository root is the nearest directory upwards holding `.git`, or the working directory when there is
none. Claude Code's skill goes in `ROOT/.claude/skills/nemo` and its hook in
`ROOT/.claude/settings.local.json`; the other agents use `ROOT/.agents/skills/nemo`, and Codex's hook is
unsupported in this scope.

## Commands the installed files run

### CLI-SKILL-014: The guide
Verification: unit
`nemo skill show` writes the guide out without talking to any server. The hidden `nemo __internal skill
[--feature-session-naming=BOOL]` (default true) prints the same guide, with a section on labelling the
session that depends on the flag; `skill show` equals `__internal skill --feature-session-naming=false`.
The guide is markdown written for agents: the session/window/block vocabulary (window = tab, block =
pane), `NEMO_BLOCK`/`REX_BLOCK`, target resolution, and the use of `run`, `split`, `send`, `send-key`,
`capture`, `wait`, `events`, `attach` and `ghostty`. `__internal` does not appear in help. A `rex` stub
installed by the reference also works when `rex` is nemo, because the command names match.

### CLI-SKILL-015: Session-start context
Verification: unit
The hidden `nemo __internal session-start --agent ID [--feature-session-naming=BOOL]` prints nothing
outside a nemo pane (no `NEMO_BLOCK`/`REX_BLOCK`). Inside one, it prints a short markdown note giving the
pane's `NEMO_BLOCK` and `NEMO_SERVER`, that commands default to the pane's session, how to find more
(`nemo whoami --json`, `nemo skill show`) and, when session naming is on, to label the session. It
always exits 0 and contacts no server.

### CLI-SKILL-016: JSON output
Verification: unit
`status --json` prints `{"scope":"user"|"project","harnesses":[{"id","detected","session_naming"?,
"items":[{"kind":"skill"|"hook","path"?,"state"}]}]}`, with `path` absent for an unsupported hook.
`setup --json` and `remove --json` print `{"dry_run","action":"install"|"remove","scope","steps":
[{"harnesses":[ID…],"kind","path"?,"change","reason"?}]}`. Paths are absolute. The exit status is the same
as in the text form.

## Environment variables

### OPS-ENV-001: `NEMO_*` first, `REX_*` as aliases
Verification: unit
Wherever the CLI reads one of its variables (`BLOCK`, `SESSION`, `SERVER`, `CONFIG`) it reads
`NEMO_name` and falls back to `REX_name` when that is unset or empty, so a `NEMO_*` value always wins
(constitution §4.3). The server sets both names in every pane (TERM-ENV-001).

### CLI-SKILL-017: No client default from the environment
Verification: unit
`-C` is the only way to pick a client. `NEMO_CLIENT` and `REX_CLIENT` are not read as its default: with
`REX_CLIENT` set to an unknown client, the reference's `open`, `actions` and `do -e` behave exactly as
without it (observed).

## Open questions
- None open. (Settled: `REX_CLIENT` is not a default for `-C`, see CLI-SKILL-017; `NEMO_RUNTIME_DIR` and
  `NEMO_STATE_DIR` accept `REX_*` aliases like the other variables.)

## Changelog
- 2026-12-17: first draft from the reference's observed behaviour.
