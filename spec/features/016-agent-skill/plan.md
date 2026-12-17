# 016 plan: agent skill

## Constitution check
- Clean room (§4): the guide (`internal/cli/skillguide/guide.md`), the skill stub, the hook note and every
  help text are written for nemo. Only identifiers are shared with the reference: command and flag names,
  agent IDs, JSON field names, state and change words.
- Naming (§4.3): the skill is `nemo`, files run `nemo`, the guide documents `NEMO_*` and mentions the
  `REX_*` aliases (DEV-002).
- No network (§8): no subcommand contacts a server.

## Packages
- `internal/cli/skill.go`: the `skill` command (`status`, `setup`, `remove`, `show`), the hidden
  `__internal` command (`skill`, `session-start`), text and JSON output.
- `internal/cli/skill_agents.go`: the agent table, scopes and paths, detection, item states, and plans.
  A plan is a list of steps, each with an optional `apply` function, so `--dry-run` is the same plan
  without applying it.
- `internal/cli/skill_json.go`: an order-preserving JSON object used to merge and remove the hook without
  disturbing the rest of an agent's settings file.
- `internal/cli/skillguide`: the embedded guide, with one placeholder for the session-naming section.
- `internal/cli/root.go`: registers `skill` and `__internal`.

## Test plan
- Unit tests in `internal/cli/skill_test.go` run the CLI in-process with `HOME` set to `t.TempDir()`,
  `PATH` set to an empty directory, and the agent and pane variables cleared; they never touch the real
  home. They cover detection, every state, idempotence, conflicts and `--force`, hook merging (a settings
  file survives setup + remove byte for byte), session naming, legacy removal, dry runs, project scope,
  the guide and the session-start note.
- Differential: not planned. The reference writes `rex` files and prints its own guide; the structure of
  the output (state words, change words, JSON shape) is checked by the unit tests against the observed
  reference output.
