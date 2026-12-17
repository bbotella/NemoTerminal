# Known deviations from Rex

Every intentional difference between nemo and the reference Rex is listed here. The differential harness
reads this file and reports matching differences as `deviation` instead of `fail`.

| ID | Area | Difference | Reason | Scenario(s) |
|---|---|---|---|---|
| DEV-001 | GHOSTTY | Split ratios are mirrored only approximately in Ghostty | Ghostty's AppleScript offers only relative resize actions | — |
| DEV-002 | OPS | Binary, env vars and paths are named `nemo`/`NEMO_*`; the Rex names are accepted as aliases | Branding (constitution §4.3) | — |
