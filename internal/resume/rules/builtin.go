// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

// Shorthands for the flag tables below.
var (
	keep0   = Flag{Keep, ValuesNone}
	keep1   = Flag{Keep, ValuesOne}
	keepOpt = Flag{Keep, ValuesOptional}
	keepN   = Flag{Keep, ValuesMany}
	drop0   = Flag{Drop, ValuesNone}
	drop1   = Flag{Drop, ValuesOne}
	dropOpt = Flag{Drop, ValuesOptional}
	dropN   = Flag{Drop, ValuesMany}
	refuse0 = Flag{Refuse, ValuesNone}
)

// claudeFlags is the flag table of the claude rule (RESUME-RULE-040). It
// keeps what shapes a session (model, permissions, tools, prompts, plugins)
// and drops what selects or creates a session or a workspace, since the
// restart names the session itself. Non-interactive and one-shot modes
// (print, background, help, version) are refused, and so is everything
// that only works with them, by being left out.
var claudeFlags = map[string]Flag{
	"--add-dir":                            keepN,
	"--agent":                              keep1,
	"--agents":                             keep1,
	"--allow-dangerously-skip-permissions": keep0,
	"--allowedTools":                       keepN,
	"--allowed-tools":                      keepN,
	"--append-system-prompt":               keep1,
	"--autocompact":                        keep1,
	"--ax-screen-reader":                   keep0,
	"--bare":                               keep0,
	"--betas":                              keepN,
	"--brief":                              keep0,
	"--chrome":                             keep0,
	"--dangerously-skip-permissions":       keep0,
	"-d":                                   keepOpt,
	"--debug":                              keepOpt,
	"--debug-file":                         keep1,
	"--disable-slash-commands":             keep0,
	"--disallowedTools":                    keepN,
	"--disallowed-tools":                   keepN,
	"--effort":                             keep1,
	"--exclude-dynamic-system-prompt-sections": keep0,
	"--fallback-model":                         keep1,
	"--ide":                                    keep0,
	"--mcp-config":                             keepN,
	"--model":                                  keep1,
	"-n":                                       keep1,
	"--name":                                   keep1,
	"--no-chrome":                              keep0,
	"--permission-mode":                        keep1,
	"--plugin-dir":                             keep1,
	"--plugin-url":                             keep1,
	"--prompt-suggestions":                     keepOpt,
	"--remote-control":                         keepOpt,
	"--remote-control-session-name-prefix":     keep1,
	"--restricted":                             keep0,
	"--safe-mode":                              keep0,
	"--setting-sources":                        keep1,
	"--settings":                               keep1,
	"--strict-mcp-config":                      keep0,
	"--system-prompt":                          keep1,
	"--system-prompt-snapshot":                 keep1,
	"--tools":                                  keepN,
	"--verbose":                                keep0,

	"-c":             drop0,
	"--continue":     drop0,
	"--file":         dropN,
	"--fork-session": drop0,
	"--from-pr":      dropOpt,
	"-r":             dropOpt,
	"--resume":       dropOpt,
	"--session-id":   drop1,
	"--teleport":     dropOpt,
	"--tmux":         drop0,
	"-w":             dropOpt,
	"--worktree":     dropOpt,

	"-p":           refuse0,
	"--print":      refuse0,
	"--bg":         refuse0,
	"--background": refuse0,
	"-h":           refuse0,
	"--help":       refuse0,
	"-v":           refuse0,
	"--version":    refuse0,
}

// copilotFlags matches the reference's table: 57 kept, 10 dropped.
var copilotFlags = map[string]Flag{
	"--allow-all-mcp-server-instructions": keep0,
	"--assisted-approval":                 keep0,
	"--auto-tier":                         keep1,
	"--disable-client-telemetry":          keep0,
	"--dynamic-retrieval":                 keep1,
	"--extension-sdk-path":                keep1,
	"--fleet":                             drop0,
	"--max-ai-credits":                    keep1,
	"--mcp-github-auth":                   keep1,
	"--no-eager-powershell-resolution":    keep0,
	"--sync-session":                      keepOpt,
	"--usage-output-file":                 keep1,

	"--model":                       keep1,
	"--agent":                       keep1,
	"--mode":                        keep1,
	"--plan":                        keep0,
	"--autopilot":                   keep0,
	"--max-autopilot-continues":     keep1,
	"--reasoning-effort":            keep1,
	"--context":                     keep1,
	"--sandbox":                     keep0,
	"--yolo":                        keep0,
	"--allow-all":                   keep0,
	"--allow-all-tools":             keep0,
	"--allow-all-paths":             keep0,
	"--allow-all-urls":              keep0,
	"--allow-tool":                  keepN,
	"--deny-tool":                   keepN,
	"--allow-url":                   keepN,
	"--deny-url":                    keepN,
	"--available-tools":             keepN,
	"--excluded-tools":              keepN,
	"--add-dir":                     keep1,
	"--disallow-temp-dir":           keep0,
	"--disable-mcp-server":          keep1,
	"--enable-mcp-server":           keep1,
	"--additional-mcp-config":       keep1,
	"--disable-builtin-mcps":        keep0,
	"--enable-all-github-mcp-tools": keep0,
	"--add-github-mcp-tool":         keep1,
	"--add-github-mcp-toolset":      keep1,
	"--no-custom-instructions":      keep0,
	"--plugin-dir":                  keep1,
	"--log-dir":                     keep1,
	"--log-level":                   keep1,
	"--no-color":                    keep0,
	"--banner":                      keep0,
	"--screen-reader":               keep0,
	"--stream":                      keep1,
	"--mouse":                       keepOpt,
	"--no-mouse":                    keep0,
	"--no-auto-update":              keep0,
	"--experimental":                keep0,
	"--no-experimental":             keep0,
	"--bash-env":                    keepOpt,
	"--no-bash-env":                 keep0,
	"--secret-env-vars":             keepN,
	"--no-ask-user":                 keep0,

	"--continue":    drop0,
	"-r":            dropOpt,
	"--resume":      dropOpt,
	"--session-id":  drop1,
	"-n":            drop1,
	"--name":        drop1,
	"-i":            drop1,
	"--interactive": drop1,
	"-C":            drop1,
}

// crushFlags matches the reference's table: 8 kept, 6 dropped.
var crushFlags = map[string]Flag{
	"-yy": keep0,

	"-D":         keep1,
	"--data-dir": keep1,
	"-d":         keep0,
	"--debug":    keep0,
	"-y":         keep0,
	"--yolo":     keep0,
	"--prompt":   keep1,

	"-c":         drop1,
	"--cwd":      drop1,
	"-s":         drop1,
	"--session":  drop1,
	"-C":         drop0,
	"--continue": drop0,
}

// geminiFlags matches the reference's table: 20 kept, 8 dropped.
var geminiFlags = map[string]Flag{
	"--session-file": drop1,

	"-m":                         keep1,
	"--model":                    keep1,
	"-s":                         keep0,
	"--sandbox":                  keep0,
	"-d":                         keep0,
	"--debug":                    keep0,
	"-y":                         keep0,
	"--yolo":                     keep0,
	"--approval-mode":            keep1,
	"--policy":                   keep1,
	"--admin-policy":             keep1,
	"--allowed-mcp-server-names": keep1,
	"--allowed-tools":            keep1,
	"-e":                         keep1,
	"--extensions":               keep1,
	"--include-directories":      keep1,
	"--screen-reader":            keep0,
	"--raw-output":               keep0,
	"--accept-raw-output-risk":   keep0,
	"--skip-trust":               keep0,

	"-i":                   drop1,
	"--prompt-interactive": drop1,
	"-r":                   dropOpt,
	"--resume":             dropOpt,
	"--session-id":         drop1,
	"-w":                   dropOpt,
	"--worktree":           dropOpt,
}

// vibeFlags matches the reference's table: 9 kept, 7 dropped.
var vibeFlags = map[string]Flag{
	"--approval-policy": keep1,
	"--smart-approve":   keep0,
	"--thinking":        drop1,
	"--worktree":        dropOpt,

	"--agent":          keep1,
	"--auto-approve":   keep0,
	"--yolo":           keep0,
	"--trust":          keep0,
	"--enabled-tools":  keep1,
	"--disabled-tools": keep1,
	"--add-dir":        keep1,

	"-c":         drop0,
	"--continue": drop0,
	"--resume":   dropOpt,
	"--workdir":  drop1,
	"--model":    drop1,
}

// Builtin returns the rules nemo ships, in name order (RESUME-RULE-040).
// Each call returns a fresh copy.
func Builtin() *Rules {
	return New(
		Rule{
			Name:    "claude",
			Command: []Matcher{Exact("claude"), Exact("--resume"), UUID("")},
			Flags:   claudeFlags,
			Except:  []string{"mcp", "ultrareview", "attach", "agents"},
			Env:     []string{"CLAUDE_CONFIG_DIR"},
		},
		Rule{
			Name:    "codex",
			Command: []Matcher{Exact("codex"), Exact("resume"), UUID("")},
			Env:     []string{"CODEX_HOME"},
		},
		Rule{
			Name:    "copilot",
			Command: []Matcher{Exact("copilot"), Exact("--resume"), UUID("")},
			Flags:   copilotFlags,
			Except:  []string{"init", "workflow"},
		},
		Rule{
			Name:    "crush",
			Command: []Matcher{Exact("crush"), Exact("--session"), UUID("")},
			Flags:   crushFlags,
			Except:  []string{"run", "server"},
			Env:     []string{"CRUSH_DATA_DIR"},
		},
		Rule{
			Name:    "gemini",
			Command: []Matcher{Exact("gemini"), Exact("--resume"), UUID("")},
			Flags:   geminiFlags,
			Env:     []string{"GEMINI_CLI_HOME"},
		},
		Rule{
			Name:    "opencode",
			Command: []Matcher{Exact("opencode"), Exact("--session"), ID("")},
			Env:     []string{"OPENCODE_DB"},
		},
		Rule{
			Name:    "pi",
			Command: []Matcher{Exact("pi"), Exact("--session"), UUID("")},
			Env:     []string{"PI_CODING_AGENT_DIR"},
		},
		Rule{
			Name:    "vibe",
			Command: []Matcher{Exact("vibe"), Exact("--resume"), UUID("")},
			Flags:   vibeFlags,
		},
	)
}
