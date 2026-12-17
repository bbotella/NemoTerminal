// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

// Report is `nemo terminfo status --json` (TI-STATUS-002). Field names
// follow the reference where nemo has the same concept.
type Report struct {
	Term              string   `json:"term"`
	Reason            string   `json:"reason"`
	Entry             string   `json:"entry"`
	EntryOwner        string   `json:"entry_owner"`
	Searched          []string `json:"searched"`
	Guard             string   `json:"guard,omitempty"`
	GuardDetail       string   `json:"guard_detail,omitempty"`
	SSHClient         string   `json:"ssh_client"`
	SSHVersion        string   `json:"ssh_version"`
	SSHSupportsSetenv bool     `json:"ssh_supports_setenv"`
	SSHTimedOut       bool     `json:"ssh_timed_out"`
	GuardFile         string   `json:"guard_file"`
	GuardFileState    string   `json:"guard_file_state"`
	IncludeFile       string   `json:"include_file"`
	IncludeLine       string   `json:"include_line"`
	HostsFile         string   `json:"hosts_file"`
	Hosts             []string `json:"hosts"`
	DowngradeInEffect bool     `json:"downgrade_in_effect"`
	GuardWorksAlone   bool     `json:"guard_works_alone"`
	AutoTerm          string   `json:"auto_term"`
	AutoReason        string   `json:"auto_reason"`
	Mode              string   `json:"mode"`
	ModeVar           string   `json:"mode_var,omitempty"`
	Conclusion        string   `json:"conclusion"`
	Fix               string   `json:"fix,omitempty"`
}

// Status examines the account the way a server started with this Env
// would, and changes nothing (TI-STATUS-001). The only file it writes is a
// throwaway copy of the guard in the temporary directory.
func Status(e Env) Report {
	r := Report{
		Searched:       e.SearchDirs(),
		GuardFile:      e.GuardPath(),
		GuardFileState: e.GuardFileState(),
		IncludeFile:    e.SSHConfigPath(),
		IncludeLine:    e.IncludeState(),
		HostsFile:      e.HostsPath(),
		Hosts:          e.Hosts(),
		Mode:           e.Mode,
		ModeVar:        e.ModeVar,
	}
	auto := Auto(e)
	r.Entry, r.EntryOwner = auto.Entry, auto.Owner.String()
	r.AutoTerm, r.AutoReason = auto.Term, auto.Reason
	// The ssh side is examined even without the entry, so that the report
	// is complete.
	ssh := auto.SSH
	if auto.Owner != OwnerNemo {
		ssh = e.ProbeSSH()
	}
	r.SSHClient, r.SSHVersion, r.SSHSupportsSetenv, r.SSHTimedOut = ssh.Client, ssh.Version, ssh.SetEnvOK, ssh.TimedOut
	r.Guard, r.GuardDetail, r.GuardWorksAlone = ssh.Guard, ssh.Detail, ssh.WorksAlone
	r.DowngradeInEffect = ssh.Guard == GuardActive
	d := Decide(e)
	r.Term, r.Reason = d.Term, d.Reason

	ready := auto.Term == Name
	switch {
	case ready && r.Term == Name:
		r.Conclusion = "Ready: new panes get TERM=" + Name + "."
	case ready:
		r.Conclusion = "Ready, but " + e.ModeVar + " overrides it: new panes get TERM=" + r.Term + ". Unset " + e.ModeVar + " to use " + Name + "."
	case auto.Entry == "":
		r.Conclusion = "Not ready: the " + Name + " entry is not installed for this account."
		r.Fix = "nemo terminfo setup"
	case auto.Owner == OwnerOther:
		r.Conclusion = "Not ready: a different " + Name + " is installed (" + auto.Entry + ", probably the reference Rex's). " +
			"Programs started with TERM=" + Name + " read it, and it lists features nemo's panes lack, so nemo gives its panes " + Fallback + "."
		r.Fix = "nemo terminfo setup --force, if nothing else on this account needs that entry (remove puts it back)"
	case ssh.TimedOut:
		r.Conclusion = "Not ready: " + ssh.Detail + ", so a server would not trust the guard."
		r.Fix = "make the Match exec commands in your ssh configuration answer quickly"
	case ssh.Guard != GuardActive && r.IncludeLine == StNotFirst:
		r.Conclusion = "Not ready: the guard's Include line is not at the top of " + e.SSHConfigPath() + ", and something read before it wins."
		r.Fix = "move the Include line to the top of " + e.SSHConfigPath()
	default:
		r.Conclusion = "Not ready: ssh would pass " + Name + " on to hosts that may lack the entry."
		r.Fix = "nemo terminfo setup"
	}
	if !ready && r.Term != Fallback {
		r.Conclusion += " " + e.ModeVar + " names " + r.Term + ", which new panes get anyway."
	}
	return r
}
