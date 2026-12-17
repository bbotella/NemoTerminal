// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

// Untrusted reasons. The set is fixed: these strings appear in the
// untrusted_reason field of program_resume_records (RESUME-RULE-030).
const (
	// ReasonNoRule: no rule names the program, or none whose command the
	// report fits.
	ReasonNoRule = "no_rule"
	// ReasonDirNotAllowed: the record's directory is outside the rule's dirs.
	ReasonDirNotAllowed = "dir_not_allowed"
	// ReasonFlagNotListed: the launch line has a flag the rule does not
	// list, or one it refuses.
	ReasonFlagNotListed = "flag_not_listed"
	// ReasonFlagValue: a listed flag's values do not fit its arity.
	ReasonFlagValue = "flag_value"
	// ReasonWordExcepted: the first plain argument is an except word.
	ReasonWordExcepted = "word_excepted"
	// ReasonExtraArgument: a detected command line has a plain argument the
	// rule's command does not name.
	ReasonExtraArgument = "extra_argument"
	// ReasonFlagsDiffer: either a reported command has arguments beyond the
	// end of a rule that lists no flags, or a saved command carries something
	// the rule has stopped keeping.
	ReasonFlagsDiffer = "flags_differ"
	// ReasonProgramDiffers: the reporting process is not the program the
	// command starts.
	ReasonProgramDiffers = "program_differs"
	// ReasonProgramNotFound: no absolute PATH entry holds the program
	// (produced by Lookup).
	ReasonProgramNotFound = "program_not_found"
	// ReasonProgramInDir: each file that PATH resolves lies in the program's
	// own directory, and the process actually running is none of them
	// (produced by Lookup).
	ReasonProgramInDir = "program_in_dir"
	// ReasonWrapped: the process runs under a parent that is not a shell.
	ReasonWrapped = "wrapped"
	// ReasonLaunchUnreadable: the process's command line could not be read
	// but the rule needs it.
	ReasonLaunchUnreadable = "launch_unreadable"
	// ReasonConfigIncomplete: the configuration never loaded in full.
	ReasonConfigIncomplete = "config_incomplete"
)

// Reasons lists every untrusted reason, in the order of the spec.
var Reasons = []string{
	ReasonNoRule, ReasonDirNotAllowed, ReasonFlagNotListed, ReasonFlagValue,
	ReasonWordExcepted, ReasonExtraArgument, ReasonFlagsDiffer,
	ReasonProgramDiffers, ReasonProgramNotFound, ReasonProgramInDir,
	ReasonWrapped, ReasonLaunchUnreadable, ReasonConfigIncomplete,
}
