// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package rules is the trust-rule engine of program resume. Given what a
// program reported over OSC 7577 and what the operating system says about
// the reporting process, it decides whether a restart may run the reported
// command again, and which argument vector it runs.
//
// The normative description is spec/features/010-resume/rules.md; the
// requirement IDs quoted in comments (RESUME-RULE-xxx) refer to it.
//
// There are two entry points. Evaluate judges a report (the reporting
// path). Detect judges a foreground process that reported nothing, using
// only rules marked Detect (the detect path). Recheck judges a command
// saved earlier against the rules in force now. Lookup resolves the program
// file a restart executes.
//
// The package is pure apart from OSFS: it starts no processes and reads no
// files unless the caller hands it an FS that does.
package rules
