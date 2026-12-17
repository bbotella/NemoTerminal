# 010 Program resume: trust rules

Status: implemented in `internal/resume/rules`; the server's policy, with rules read from init.lua (tasks T6, T7).

Sources, marked per requirement:

- **rex-observed**: checked against Rex 1.0.1 on the isolated test server. The test server runs with
  `--restore=false`, so its panes get no `OSC7577_TOKEN` and no live report could be made; what was
  observed is what `rex config check FILE` prints when it loads a file of rule settings (the built-in rule
  set, flag membership and value counts, placeholders, and which rule mistakes leave a rule out).
- **rex-docs**: behaviour described by the reference documentation, not yet observed live.
- **nemo-choice**: a decision the reference leaves open, or where nemo differs on purpose.

The engine is pure: it is handed the report, what the OS said about the reporting process, the record's
directory and the server user's home, and returns a decision. File system checks (the executable a
restart runs) are a separate function with an injected file system.

## Requirements

### RESUME-RULE-001: Two paths
Verification: unit
Source: rex-docs. A program comes back either because it reported a command that a rule trusts (the
reporting path, `Evaluate`) or because a rule marked `detect` recognises its command line (the detect path,
`Detect`). A detect rule never judges a report and a reporting rule never detects: a detect pattern may
hold wildcard arguments that would let a reporting program choose what runs.

### RESUME-RULE-002: Rule shape
Verification: unit
Source: rex-docs. A rule has a name without dots, a command (a program element followed by argument
matchers), an optional flags table, optional allowed directories, optional except words, a detect switch
and, for detect rules only, a fixed `run` command. Rules are kept in order; the order decides between two
rules that both fit. (nemo addition: `env`, the variables a restart keeps, is carried for description
only; the reference prints it in `config check`.)

### RESUME-RULE-003: Argument matchers
Verification: unit
Source: rex-docs, placeholders rex-observed. After the program, each command element matches one
argument: an exact word, one of several words, a UUID (8-4-4-4-12 hex digits; nemo accepts either case of
hex digit, nemo-choice), an ID (1 to 128 ASCII letters, digits or underscores), a name, a path under a
directory, or (detect only) any argument. UUID, ID and name matchers may carry a prefix that must appear
exactly, case-sensitively, before the rest. A name (nemo-choice for the exact set) is 1 to 255 characters
from letters, digits and `. _ - / : @ +`, does not start with `-` or `/`, and has no empty, `.` or `..`
path component. The program element is an exact word or a list of words, each a bare name or an
absolute path.

### RESUME-RULE-004: Paths under a directory
Verification: unit
Source: rex-docs. The under matcher takes an absolute path strictly inside its directory, never the
directory itself. The comparison is textual and case-sensitive; an argument with any `..` component never
matches. `~` in the directory stands for the server user's home; with no usable home such a matcher
matches nothing. In detect rules only, a relative argument is taken relative to the program's directory.
The caller re-checks the path after following links just before a restart.

### RESUME-RULE-005: Allowed directories
Verification: unit
Source: rex-docs. A rule with `dir` trusts only records whose directory is one of the listed directories
or inside one (subtree, textual, case-sensitive). A record without a directory fails such a rule. The
reason is `dir_not_allowed`.

### RESUME-RULE-006: Which process is the program
Verification: unit
Source: rex-docs; details nemo-choice. The first word of a report is either an absolute path or a bare name.
- A rule naming the exact reported path is tried before rules naming its file name.
- A bare report matches rules naming that word; it also matches a rule naming an absolute path with that
  file name, and the restart then runs the rule's path.
- A relative report path is never matched by name (`no_rule`).
- The process must be the program: for a name, the executable's file name, the first word of its command
  line, or, when the process is an interpreter (`node`, `nodejs`, `bun`), the file name of the script it
  runs (the first non-option argument). For a path, the path must lead (after `Input.Resolve`, which
  follows links) to the executable or the interpreter's script; the first word of the command line counts
  as the file only when the executable path is unknown. Otherwise the reason is `program_differs`, so a
  report of `/tmp/x/codex` by `/opt/homebrew/bin/codex` is refused. With nothing known about the process
  the reason is `launch_unreadable`.
Among rules naming the program, the first whose command elements fit the report is used; when none fits,
the reason is `no_rule`.

### RESUME-RULE-007: Wrapped programs
Verification: unit
Source: rex-docs. A process whose parent is neither a shell nor the program itself is not trusted
(`wrapped`), on both paths; the caller decides what counts as wrapped. Order of checks on the reporting
path (nemo-choice): rule and command, process identity, wrapped, directory, flags.

### RESUME-RULE-010: Rules without flags
Verification: unit
Source: rex-docs. On the reporting path, a rule without a flags table trusts exactly its command: if the
report goes on past it, the reason is `flags_differ`. The process's command line is not read, so an
unreadable one does not matter. The restart runs the report.

### RESUME-RULE-011: Flag values
Verification: unit
Source: rex-docs, value counts rex-observed. A flag takes no value, exactly one (the next argument, even
one starting with `-`), an optional one (taken from the next argument only if that does not begin
with `-`), or many (the following arguments up to one starting with `-`; nemo requires at least one,
nemo-choice). A long flag may carry its value attached, `--name=value`; that counts as its one value
(for many, more may follow).
An attached value on a no-value flag, or a missing value, gives `flag_value`. Short flags never take an
attached value: `-p2200` is looked up as a flag named `-p2200`.

### RESUME-RULE-012: Restart command on the reporting path
Verification: unit
Source: rex-docs. With a flags table, the restart command is the rule's part of the report (as many words
as the rule's command) followed by the flags of the process's command line that the rule keeps, with
their values, as typed and in typed order. Dropped flags and their values are left out. Plain arguments
(prompts, subcommands) never come back, nor does anything after a bare `--`. Reported words past the
rule's command are ignored, so a flag the rule drops never comes back even when reported. A flag the rule
does not list, or refuses, gives `flag_not_listed`; an empty flags table therefore refuses every flag. An
unreadable command line gives `launch_unreadable`.

### RESUME-RULE-013: Skipping the rule's own command
Verification: unit
Source: rex-docs. When the rule's command elements open the process's command line (a program that was
itself resumed), flag reading begins after those words. Otherwise they are read as flags, so a
bare `--resume` (a session picker) is a dropped flag for the claude rule.

### RESUME-RULE-014: Except words
Verification: unit
Source: rex-docs. With except words, the first plain argument of the command line (an argument that is
neither a listed flag nor one of its values, and comes before any `--`) refuses the rule when it equals one
of them, exactly and case-sensitively (`word_excepted`). Except needs a flags table.

### RESUME-RULE-015: Judging a saved command again
Verification: unit
Source: nemo-choice (the reference judges saved records again at restart, rex-docs; this is how). `Recheck`
takes a saved restart command and the record's directory. The program and the command elements must fit a
rule in force (`no_rule`), the directory must be allowed (`dir_not_allowed`), and everything after the
rule's command must be flags the rule keeps with fitting values: an unlisted or refused flag gives
`flag_not_listed`, a dropped flag or a plain word gives `flags_differ`, a bad value `flag_value`. A rule
without flags accepts nothing after its command (`flags_differ`). The process is not consulted.

### RESUME-RULE-020: Rule mistakes
Verification: unit
Source: rex-observed (the reference leaves such a rule out with a warning). `Validate` refuses: an empty
or dotted name, an empty command, a program element that is not a word or list of words, an under matcher
or `dir` entry that is neither absolute nor starting with `~`, an any matcher outside a detect rule,
except without flags, an except word that is empty, starts with `-` or holds a space, a flag name that
does not start with `-` or holds `=` or a space, `run` without detect, and an empty `run`. A program
element like `./tool` or `~/bin/tool` is accepted, as the reference keeps it, but never matches.

### RESUME-RULE-021: Describing rules
Verification: unit
Source: rex-observed. A command is described with placeholders: `<uuid>`, `<id>`, `<name>` (each after
its prefix, as in `T-<uuid>`), `<one of a, b>`, `<path under DIR>`, `<any argument>`; words that are
empty or hold spaces are quoted. Flag counts give kept and dropped flags; refused flags count in neither.

### RESUME-RULE-030: Untrusted reasons
Verification: unit
Source: rex-docs. An untrusted decision carries exactly one of: `no_rule`, `dir_not_allowed`,
`flag_not_listed`, `flag_value`, `word_excepted`, `extra_argument`, `flags_differ`, `program_differs`,
`program_not_found`, `program_in_dir`, `wrapped`, `launch_unreadable`, `config_incomplete`. An empty
report is `no_rule`.

### RESUME-RULE-031: Configuration that never loaded
Verification: unit
Source: rex-docs. Until a configuration has loaded in full, nothing is trusted: reports and rechecks give
`config_incomplete`, and detection names no program. A nil or zero rule set behaves this way; `New` and
`Builtin` give complete sets.

### RESUME-RULE-032: The file a restart runs
Verification: unit
Source: rex-docs; tie-breaking nemo-choice. `Lookup` finds the executable for a trusted command's program.
An absolute program must be an executable file and, when the running files are known, the same file as
one of them (else `program_not_found` or `program_differs`). A bare name is searched in the absolute
entries of the `PATH` the program started with; empty and relative entries are skipped. The first file
found that is the running program (its executable, or the script an interpreter ran) is used. If none is:
no file found is `program_not_found`; every file found inside the program's directory is
`program_in_dir`; otherwise `program_differs`. When the running files are unknown, the first file found
outside the program's directory is used.

### RESUME-RULE-033: Decision contents
Verification: unit
Source: rex-docs; untrusted contents nemo-choice. A trusted decision names its rule and the command a
restart runs; `ReportedCommand` is set only when the report differs from it. An untrusted reporting
decision holds the report as its command and, when a rule fitted before a later check failed, that rule's
name. The decision never shares memory with its input.

### RESUME-RULE-040: Built-in rules
Verification: unit
Source: rex-observed. nemo ships these rules, all reporting rules for any directory:

| Rule | Command | Flags | Except |
|---|---|---|---|
| claude | `claude --resume <uuid>` | kept 44, dropped 12 | mcp, ultrareview, attach, agents |
| codex | `codex resume <uuid>` | no flags | |
| copilot | `copilot --resume <uuid>` | approximate, see 041 | init, workflow |
| crush | `crush --session <uuid>` | approximate | run, server |
| gemini | `gemini --resume <uuid>` | approximate | |
| opencode | `opencode --session <id>` | no flags | |
| pi | `pi --session <uuid>` | no flags | |
| vibe | `vibe --resume <uuid>` | approximate | |

The claude table was reconstructed from `claude --help` (Claude Code 2.1.345) and matches the reference
flag by flag: membership and value count of every option in that help text were confirmed through
`config check`. It keeps what shapes a session: model, effort, permission mode and permission bypass,
allowed and denied tools, prompts added to the system prompt, settings, agents, plugins, MCP
configuration, directories, debug output and display options. It drops what picks or creates a session
or workspace, since the restart names the session itself: `-c/--continue`, `-r/--resume`,
`--session-id`, `--fork-session`, `--from-pr`, `--teleport`, `-w/--worktree`, `--tmux`, `--file`. Print
mode, background sessions, help and version are refused, and options that only work with print mode or
start a cloud or desktop session are not listed, so a launch line with them is not trusted. The rules
also name the variables a restart keeps (claude `CLAUDE_CONFIG_DIR`, codex `CODEX_HOME`, crush
`CRUSH_DATA_DIR`, gemini `GEMINI_CLI_HOME`, opencode `OPENCODE_DB`, pi `PI_CODING_AGENT_DIR`).

### RESUME-RULE-041: Flag tables of the built-in rules
Verification: unit
Source: rex-observed. Every built-in rule's flag table matches the reference's, flag for flag, as
`config check --json` lists them (Rex 1.0.1); `crush` includes `-yy`. No built-in table lists a refused
flag: the flags a rule refuses are the ones it leaves out, so claude lists 56 flags.

### RESUME-RULE-050: Detecting a program
Verification: unit
Source: rex-docs. `Detect` looks only at detect rules whose program element names the foreground process:
a bare word equal to the first word of its command line, that word's file name, the executable's file
name or an interpreter's script name; an absolute word equal to the executable (or, if that is unknown,
to the first word). When no detect rule names it, there is no record at all. The arguments must equal the
rule's elements one for one: a word that does not fit, or a missing one, gives `no_rule`; a plain
argument beyond them gives `extra_argument`. After a `--`, every argument is plain. When several rules
name the program, the first that trusts it wins; if none does, the first one's reason is given.

### RESUME-RULE-051: Flags on a detected command line
Verification: unit
Source: rex-docs. No flag may appear unless the rule lists it, whether before, between or after the
words, and values follow RESUME-RULE-011. A detect rule without a flags table allows no flag at all
(`flag_not_listed`); an unlisted or refused flag gives the same. Except words apply as on the reporting
path.

### RESUME-RULE-052: Detected records that are refused
Verification: unit
Source: rex-docs. If the program is named by a rule that then refuses it, the decision's command is
just the program word. Wrapped processes, directories outside `dir` and an unreadable command line are refused
with their reasons. The built-in rules contain no detect rule.

### RESUME-RULE-053: Fixed run commands
Verification: unit
Source: rex-docs. Trailing empty arguments of a detected command line are ignored. A rule with `run`
restarts exactly that command, with nothing from the command line, not even kept flags.

### RESUME-RULE-054: Restarted name of a detected program
Verification: unit
Source: rex-docs. A detected program is restarted under the rule's program word (`htop`, not
`/opt/homebrew/bin/htop`), which the caller then looks up (RESUME-RULE-032); a rule naming an absolute
path comes back as that path. The rest is the command line as typed, minus dropped flags and their values.

### RESUME-RULE-060: Settings from init.lua
Verification: conformance
Source: rex-observed. The rules in force are the built-in rules changed by the file's `rex.set` calls
under `resume.`, replayed in file order (`Apply`). The keys are `resume.defaults`,
`resume.trust.NAME` (a whole rule, or `false`), `resume.trust.NAME.MEMBER` (one member) and
`resume.trust.NAME.flags.FLAG` (one flag, named by the rest of the key past `flags.`, dots included),
`resume.trust.NAME.env.VAR` (one variable, named the same way) and, below any other member, a path whose
dots each go one table deeper (`resume.trust.NAME.x.y` sets `y` in table `x`). A table set at
`resume.trust` sets each rule it holds, as if each were its own line. The name is everything between
`resume.trust.` and the next dot. Rules in force are kept in name order (nemo-choice; the reference
lists them that way). A file with no such setting gives exactly the built-in rules.

### RESUME-RULE-061: Whole rules and parts
Verification: unit
Source: rex-docs, rex-observed. A rule's members are `command`, `flags`, `dir`, `except`, `detect`, `run`
and `env`. A whole rule replaces whatever had that name, built-in parts included; a part replaces one
member and keeps the rest. Later lines win: a whole rule written below a part wipes that part out as well.
`command` is a list: the first element a word or a list of words, each later one a word, a list of
words, or a `rex.match` matcher (`uuid`, `id` and `name` with an optional `prefix`, `under` with a
directory, `any`). `dir` and `except` take a word, a list of words, or `false` for none; an empty table
counts as an empty list. `flags` must be a table: `false` there is a mistake. `detect` is a boolean, `run` a list of words, `env` a table of variable names
set to `"keep"`; a list of names is a mistake (observed). After the last line each rule is read and then
checked as in RESUME-RULE-020.

### RESUME-RULE-062: Flags in settings
Verification: unit
Source: rex-docs, rex-observed. In a flags table a flag is `"keep"`, `"drop"`, `"refuse"`, `false`
(the same as `"refuse"`), a one-element list holding one of those words, or a table with the word first
or as `action` and an optional `values` of `1`, `"optional"`, `"many"` or `"none"`.
`resume.trust.NAME.flags.FLAG = false` removes the flag from the rule's table; `"refuse"` keeps it listed as
refused; `"keep"` or `"drop"` change only the action of a listed flag, which keeps its value count; a
table sets action and values. `resume.trust.NAME.flags` replaces the whole table and forgets earlier
single-flag changes. `resume.trust.NAME.env.VAR` works the same way on the `env` table: `false` removes
the variable, any other value sets it, and setting `env` whole forgets earlier single-variable changes.

### RESUME-RULE-063: Turning the built-ins off
Verification: conformance
Source: rex-docs, rex-observed. `resume.defaults = false` (the last such line counts) leaves out every
built-in rule that the file did not set in full; one the file set in full stays, whatever its name.
Each partial change to a built-in left out this way gets a warning at its line.

### RESUME-RULE-064: Rules not in force
Verification: conformance
Source: rex-observed. A rule is not in force for one of three reasons: `removed` (a built-in set to
`false`), `defaults_off` (RESUME-RULE-063) or `mistake`. A mistake drops only its own rule and warns
at the responsible line: the one that set the faulty flag or member, otherwise the one that set the
whole rule. When the faulty line only adjusted a built-in, that entire built-in is dropped. A rule the file
made and then set to `false`, or a `false` for a name that names nothing, is not reported. Partial lines
for a rule that has no command (a new name, or a built-in removed earlier) are a mistake with a hint.
A rule name with a dot cannot be written: `resume.trust.my.tool = {...}` sets member `tool` of rule
`my`, and that unknown member is reported as such. Unknown members, actions and values get the
closest known word as a suggestion. Settings the engine cannot use at all (a `resume.defaults` that is
not a boolean, a `resume.trust` that is not a table) are skipped with a warning; `rex.set` itself
already refuses most of them (CFG-SET-002).

### RESUME-RULE-065: The report in config check
Verification: conformance
Source: rex-observed; layout and flag counts as the reference prints them.
`config check` prints `resume rules: N` (rules in force), then each rule as `  NAME (built in)` or
`  NAME (SOURCE)` followed by, when they apply: `command:`, `dir:` (or `dir: any directory` when a part
cleared it), `except:` (or `except: none`), `flags: K kept, D dropped` (a zero part left out, or
`none may be given`), `env: keeps A, B`, `detect: resumes without a report` (with `, if started with no
flags` when it keeps and drops none), `run:`. A member set by a partial line carries ` (SOURCE)`. Then
come single-flag and single-variable changes, indented further, as `FLAG removed|refused|kept|dropped[,
takes 1 value|, takes an optional value|, takes any number of values] (SOURCE)` or `VAR removed|kept
(SOURCE)`, in file order, except that for a built-in rule the entries taken out come first. Then `  not in force:` lists `NAME removed at SOURCE` and
`NAME left out for a mistake, see the warning for SOURCE` in name order, and last one line
`A, B and C off because resume.defaults is false at SOURCE`. When the file failed before its end, a
note says the rules shown are not applied. The warnings follow the file's own diagnostics: defaults
warnings, then each rule's in name order, then notes on replaced flag tables. The JSON form adds
`removed_settings` `[{key, source}]`, `settings_incomplete`, `resume_rules`
`[{name, built_in?, source ("default" for a built-in), rule, kept_env?, changes?:[{key, source, removed?}]}]`
and `resume_rules_omitted` `[{name, reason, source}]`. `changes` holds the latest line for each part, in
the order the single changes are printed, with the lines that set a whole member among them in file
order.

### RESUME-RULE-069: Resulting settings
Verification: unit, conformance
Source: rex-observed. `config check` reports the settings the file results in, not its `rex.set` lines:
`resume.defaults` once, with its last value and line, then one `resume.trust.NAME` for every rule the
file set or changed, in key order. Each has `key`, `value` (the rule after every change, in the shape
`rex.set` takes, mistakes included), `source` (the line that set the whole rule; `default` for a built-in
changed only in part; the first partial line for a rule made only of parts) and, when some line changed a
part of it, `members`, listed like `changes` of RESUME-RULE-065, `removed: true` marking a flag or variable
taken out. A rule set to `false` is not among them: a built-in removed so is listed in `removed_settings`,
and a rule the file made itself and then removed appears nowhere. A built-in the file did not touch is not
listed. The text form prints the settings that are not trust rules (`resume.defaults`).

### RESUME-RULE-066: Warnings that keep the rule
Verification: unit
Source: rex-observed. These warn but leave the rule in force: a program word that starts with `~` or is
a relative path (it can never match); a `resume.trust.NAME.flags` line that replaces a built-in's flag
table (with the counts before and after); and, in a detect rule with `run`, every command element that
can match more than one argument (whatever it matched, `run` is the same).

### RESUME-RULE-067: A rule as data
Verification: unit
Source: rex-observed. A rule is written back in the shape `rex.set` takes: `command` as a list with
matchers as `{match, prefix?}` or `{match: "under", dir}`, `flags` as a table of action words or
`{"1": action, values}`, `dir` as a word for one directory and a list for more, `except` and `run` as
lists, `detect: true` when set, `env` as `{NAME: "keep"}`. Reading that shape back gives the same rule.

### RESUME-RULE-068: Rules follow the server's config
Verification: unit
Source: rex-docs; mechanism nemo-choice. The server builds the rules from the settings of every config
load that runs to its end, at start and at each `server.config_reload`, and swaps them in at once. A
load that fails keeps the rules of the last one that worked. Until one has worked, nothing is trusted
(RESUME-RULE-031). With no config file the built-in rules apply. The settings' warnings join the load's
diagnostics, so `config reload` prints them.

## Open questions

- **Q1:** Which reason the reference gives for a refused (as opposed to unlisted) flag. nemo uses
  `flag_not_listed`.
- **Q2:** Whether the reference checks identity, wrapping and directory in the same order as nemo
  (RESUME-RULE-007). The order only changes which reason is shown when several apply.
- **Q3:** Whether many-valued flags may have zero values in the reference.
- **Q5:** The exact order in which the reference lists warnings of different kinds for one line.
- **Q4:** Windows rules (case-insensitive names, `PATHEXT`, drive letters) are not implemented.

## Changelog
- 2026-12-17: first draft; built-in tables probed with `config check` on Rex 1.0.1.
- 2026-12-17: settings from init.lua and the `config check` report (RESUME-RULE-060..068).
- 2026-12-17: resulting settings in `config check` (RESUME-RULE-069); single env entries; `flags =
  false` is a mistake; the claude table lists no refused flags. Closes DEV-019's shape difference.
