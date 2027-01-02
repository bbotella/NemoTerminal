// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osutil"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/internal/osc/resume"
	"github.com/bbotella/NemoTerminal/internal/persist"
)

// Program resume (feature 010). Programs report the command that brings
// them back (OSC 7577); a policy decides which reports are trusted; a
// restart runs the chosen trusted command in the user's shell.

// ResumeInput is what a policy decides on.
type ResumeInput struct {
	SearchPath  []string // non-nil on live inspection, never saved
	Reported    []string // argv the program reported; empty for detection
	Launch      []string // the process's command line as read from the OS, nil if unreadable
	ProgramPath string   // the process's executable path, "" if unknown
	Cwd         string
	Home        string
	Wrapped     bool // the process's parent is neither a shell nor itself
}

// ResumeDecision is a policy's verdict.
type ResumeDecision struct {
	RestartPath     string // absolute program or script, resolved when trusted
	Trusted         bool
	Rule            string
	Command         []string
	ReportedCommand []string
	UntrustedReason string
}

// ResumePolicy decides which programs resume (resume rules).
type ResumePolicy interface {
	Evaluate(ResumeInput) ResumeDecision
	// Detect decides for a program that did not report; false means no
	// rule names it.
	Detect(ResumeInput) (ResumeDecision, bool)
	// Recheck judges a saved command (in Reported) against the rules in
	// force now, at restart (RESUME-SRV-006).
	Recheck(ResumeInput) ResumeDecision
}

// ResumeReadiness is implemented by policies whose rules come from a
// configuration; Ready is false until one loaded.
type ResumeReadiness interface{ Ready() bool }

// ConfiguredResumePolicy is a ResumePolicy whose rules come from init.lua
// (RESUME-RULE-068). The server calls ApplySettings after each load of the
// config file that ran to its end, and never after one that failed, so the
// policy keeps its last good rules. Until the first call the policy must
// trust nothing (RESUME-RULE-031). ApplySettings returns the warnings the
// settings caused; it must swap its rules atomically, as decisions are
// asked for concurrently.
type ConfiguredResumePolicy interface {
	ResumePolicy
	ApplySettings(settings []nlua.Setting) []nlua.Diagnostic
}

// ResumeSettingChecker is a ResumePolicy that also checks each rex.set
// while the file loads (nlua.LoadOptions.CheckSetting, CFG-SET-002).
type ResumeSettingChecker interface {
	CheckSetting(prior []nlua.Setting, key string) string
}

// trustNothing is the policy when none is configured.
type trustNothing struct{}

func (trustNothing) Evaluate(in ResumeInput) ResumeDecision {
	return ResumeDecision{Command: in.Reported, UntrustedReason: "no_rule"}
}
func (trustNothing) Detect(ResumeInput) (ResumeDecision, bool) { return ResumeDecision{}, false }
func (trustNothing) Recheck(in ResumeInput) ResumeDecision {
	return ResumeDecision{Command: in.Reported, UntrustedReason: "no_rule"}
}

// ownerGrace is how long a record outlives its owner (observed: about 2 s),
// so that a program that ended just before the server did still resumes.
const ownerGrace = 1500 * time.Millisecond

// resumeMeta is what the server keeps beside a protocol record.
type resumeMeta struct {
	ownerName   string
	launch      []string
	programPath string
	wrapped     bool
	depth       int    // distance from the pane's first process; smaller wins
	pid         int    // detected records: the foreground process
	cwd         string // detected records: its directory
	decision    ResumeDecision
}

type resumeState struct {
	mu    sync.Mutex
	store *resume.Store
	meta  map[int]*resumeMeta
	// held are restored records kept unjudged because the rules were not
	// ready (RESUME-SRV-007); saved again until the block reports anew.
	held []persist.ResumeRecord
}

func (t *termBlock) rs() *resumeState {
	t.resumeOnce.Do(func() {
		t.resumeSt = &resumeState{store: resume.NewStore(resume.StoreConfig{UID: os.Getuid()}), meta: map[int]*resumeMeta{}}
	})
	return t.resumeSt
}

func (s *Server) policy() ResumePolicy {
	if s.cfg.ResumePolicy != nil {
		return s.cfg.ResumePolicy
	}
	return trustNothing{}
}

// handleResume applies one OSC 7577 body (RESUME-SRV-001). Runs on the read
// loop's goroutine.
func (t *termBlock) handleResume(payload []byte) {
	rep, out := resume.Verify(payload, t.token, time.Now())
	if out == resume.Ignored {
		return
	}
	st := t.rs()
	var meta *resumeMeta
	if out == resume.Accepted && !rep.Clear {
		meta = t.inspectOwner(rep.Pid, rep.Argv, rep.Cwd)
	}
	st.mu.Lock()
	_, watched := st.meta[rep.Pid]
	out = st.store.Apply(rep, out)
	switch {
	case out == resume.Accepted && meta != nil:
		st.meta[rep.Pid] = meta
	case out != resume.Ignored:
		if _, ok := st.store.Get(rep.Pid); !ok {
			delete(st.meta, rep.Pid)
		}
	}
	st.mu.Unlock()
	if out == resume.Ignored {
		return
	}
	reason := "report"
	if rep.Clear || out == resume.Rejected {
		reason = "clear"
	}
	t.emitResume(reason)
	if meta != nil && !watched {
		go t.watchOwner(rep.Pid) // one watcher per owner, however often it reports
	}
	t.srv.requestSave()
}

// inspectOwner reads what the policy needs about the reporting process.
func (t *termBlock) inspectOwner(pid int, reported []string, cwd string) *resumeMeta {
	p := procInfo(pid, "")
	argv, path := procLaunch(pid)
	m := &resumeMeta{ownerName: p.Name, launch: argv, programPath: p.Path}
	if cwd == "" {
		cwd = p.Cwd
		m.cwd = cwd
	}
	root := 0
	if t.cmd != nil && t.cmd.Process != nil {
		root = t.cmd.Process.Pid
	}
	parent := procParent(pid)
	if parent > 0 && parent != root {
		pp := procInfo(parent, "")
		m.wrapped = !isShell(pp.Name) && pp.Path != p.Path
	}
	m.depth = 64
	for d, q := 0, pid; q > 1 && d < 64; d, q = d+1, procParent(q) {
		if q == root {
			m.depth = d
			break
		}
	}
	home, _ := os.UserHomeDir()
	m.decision = t.srv.policy().Evaluate(ResumeInput{SearchPath: path, Reported: reported, Launch: m.launch,
		ProgramPath: m.programPath, Cwd: cwd, Home: home, Wrapped: m.wrapped})
	return m
}

func isShell(name string) bool {
	name = strings.TrimPrefix(filepath.Base(name), "-")
	if runtime.GOOS == "windows" && windowsShellKind(name) != "" {
		return true
	}
	_, ok := shellKinds[name]
	return ok
}

// shellKinds are the shells a program can be started through, by quoting
// style (RESUME-SRV-004).
var shellKinds = map[string]string{
	"bash": "posix", "zsh": "posix", "sh": "posix", "dash": "posix", "ash": "posix", "ksh": "posix",
	"mksh": "posix", "oksh": "posix", "pdksh": "posix", "yash": "posix", "fish": "fish", "nu": "nu", "nushell": "nu",
}

// watchOwner drops pid's record shortly after the process ends, unless the
// server is stopping (records survive a server stop) (RESUME-SRV-002).
func (t *termBlock) watchOwner(pid int) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.procDone:
			return // the pane ended: its records go with it, or the server is stopping
		case <-tick.C:
		}
		if osutil.Alive(pid) {
			st := t.rs()
			st.mu.Lock()
			_, ok := st.store.Get(pid)
			st.mu.Unlock()
			if !ok {
				return // replaced or cleared
			}
			continue
		}
		select {
		case <-t.procDone:
			return
		case <-time.After(ownerGrace):
		}
		if t.srv.isStopping() {
			return
		}
		st := t.rs()
		st.mu.Lock()
		removed := st.store.Clear(pid)
		delete(st.meta, pid)
		st.mu.Unlock()
		if removed {
			t.emitResume("owner_exited")
			t.srv.requestSave()
		}
		return
	}
}

// resumeRecords renders the records (RESUME-SRV-003); full adds the
// command (the API method), which events leave out.
func (t *termBlock) resumeRecords(full bool) []any {
	st := t.rs()
	st.mu.Lock()
	recs := st.store.List()
	// Newest report first (RESUME-SRV-003, observed).
	sort.SliceStable(recs, func(i, j int) bool { return newer(recs[i].Time, recs[i].Pid, recs[j].Time, recs[j].Pid) })
	metas := make([]*resumeMeta, len(recs))
	for i, r := range recs {
		metas[i] = st.meta[r.Pid]
	}
	st.mu.Unlock()
	// One record per block is chosen: the owner closest to the block's
	// first process, then the newest report; trust plays no part
	// (RESUME-SRV-003, observed). Records are already newest first.
	chosen := -1
	for i, m := range metas {
		if m != nil && (chosen < 0 || metas[chosen] == nil || m.depth < metas[chosen].depth) {
			chosen = i
		}
	}
	out := []any{}
	for i, r := range recs {
		m := metas[i]
		if m == nil {
			m = &resumeMeta{decision: ResumeDecision{Command: r.Argv, UntrustedReason: "no_rule"}}
		}
		cwd := r.Cwd
		if cwd == "" {
			cwd = m.cwd // the process's directory when it reported
		}
		out = append(out, recordJSON(r.Pid, m, r.Argv, cwd, r.Time, "", i == chosen, full))
	}
	if len(recs) == 0 {
		if d, m, ok := t.detected(); ok {
			out = append(out, recordJSON(m.pid, m, nil, m.cwd, time.Now().Unix(), "detected", d, full))
		}
	}
	return out
}

func recordJSON(pid int, m *resumeMeta, argv []string, cwd string, at int64, source string, chosen, full bool) obj {
	d := m.decision
	program := ""
	switch {
	case len(argv) > 0:
		program = filepath.Base(argv[0])
	case len(d.Command) > 0:
		program = filepath.Base(d.Command[0])
	}
	r := o("owner", o("pid", pid, "name", m.ownerName), "program", program)
	if d.RestartPath != "" {
		r = append(r, kv{"program_path", d.RestartPath})
	} else if len(argv) > 0 && filepath.IsAbs(argv[0]) {
		r = append(r, kv{"program_path", argv[0]})
	}
	if cwd != "" {
		r = append(r, kv{"cwd", cwd})
	}
	r = append(r, kv{"reported_at", time.Unix(at, 0).UTC().Format(time.RFC3339)})
	if chosen {
		r = append(r, kv{"chosen", true}) // records not chosen carry no field (observed)
	}
	if d.Trusted {
		r = append(r, kv{"trusted", true})
		if d.Rule != "" {
			r = append(r, kv{"rule", d.Rule})
		}
	}
	if source != "" {
		r = append(r, kv{"source", source})
	}
	if !d.Trusted && d.UntrustedReason != "" {
		r = append(r, kv{"untrusted_reason", d.UntrustedReason})
	}
	if full {
		cmd := d.Command
		if cmd == nil {
			cmd = []string{}
		}
		r = append(r, kv{"command", cmd})
		if len(d.ReportedCommand) > 0 {
			r = append(r, kv{"reported_command", d.ReportedCommand})
		}
	}
	return r
}

// detected asks the policy about the foreground program when nothing
// reported (RESUME-SRV-005).
func (t *termBlock) detected() (chosen bool, m *resumeMeta, ok bool) {
	fg := t.foreground()
	if fg <= 0 || t.cmd == nil || t.cmd.Process == nil || fg == t.cmd.Process.Pid {
		return false, nil, false
	}
	p := procInfo(fg, "")
	argv, path := procLaunch(fg)
	home, _ := os.UserHomeDir()
	m = &resumeMeta{ownerName: p.Name, launch: argv, programPath: p.Path, pid: fg, cwd: p.Cwd}
	d, named := t.srv.policy().Detect(ResumeInput{SearchPath: path, Launch: argv, ProgramPath: p.Path, Cwd: p.Cwd, Home: home})
	if !named {
		return false, nil, false
	}
	m.decision = d
	m.launch = argv
	return d.Trusted, m, true
}

func (t *termBlock) emitResume(reason string) {
	recs := t.resumeRecords(false)
	t.srv.blockEvent(t.block, "program_resume_changed", o("records", recs, "reason", reason))
}

// persistResume returns the block's records for the snapshot. The token is
// never saved (OSC7577-TOKEN-005).
func (t *termBlock) persistResume() []persist.ResumeRecord {
	st := t.rs()
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []persist.ResumeRecord
	for _, r := range st.store.List() {
		pr := persist.ResumeRecord{Pid: r.Pid, Time: r.Time, Argv: r.Argv, Cwd: r.Cwd, UID: r.UID, InFlight: r.InFlight}
		if m := st.meta[r.Pid]; m != nil {
			pr.OwnerName, pr.Launch, pr.ProgramPath, pr.Wrapped, pr.Depth = m.ownerName, m.launch, m.programPath, m.wrapped, m.depth
			if m.decision.Trusted {
				pr.Command = m.decision.Command
				pr.RestartPath = m.decision.RestartPath
			}
		}
		out = append(out, pr)
	}
	if len(out) == 0 && len(st.held) > 0 {
		return append(out, st.held...)
	}
	if len(out) == 0 {
		if _, m, ok := t.detected(); ok && m.decision.Trusted {
			out = append(out, persist.ResumeRecord{Pid: m.pid, Time: time.Now().Unix(), UID: os.Getuid(),
				OwnerName: m.ownerName, Launch: m.launch, ProgramPath: m.programPath, RestartPath: m.decision.RestartPath, Command: m.decision.Command, Detected: true, Cwd: m.cwd})
		}
	}
	return out
}

// pendingResume is a restored block's program to start.
type pendingResume struct {
	t      *termBlock
	pid    int
	args   []string
	reason string
}

// chooseResume re-evaluates a restored block's saved records under the
// rules in force now and picks at most one to resume (RESUME-SRV-006).
// Records saved in flight are dropped (OSC7577-RESTORE-007).
func (s *Server) chooseResume(t *termBlock, saved []persist.ResumeRecord, shell string) *pendingResume {
	if len(saved) == 0 || os.Getuid() == 0 {
		return nil
	}
	if r, ok := s.policy().(ResumeReadiness); ok && !r.Ready() {
		// init.lua failed to load: judge nothing now, but keep the records
		// for a later restart with working rules (RESUME-SRV-007).
		st := t.rs()
		st.mu.Lock()
		for _, r := range saved {
			if !r.InFlight {
				st.held = append(st.held, r)
			}
		}
		st.mu.Unlock()
		s.log.Info("not resuming: the resume rules are not loaded; saved programs kept for the next start")
		return nil
	}
	home, _ := os.UserHomeDir()
	// Only the record that was chosen can resume: the closest owner, then
	// the newest report. If the rules no longer trust it, nothing resumes,
	// even when another record is trusted (RESUME-SRV-006, observed).
	var pick *persist.ResumeRecord
	for i := range saved {
		r := &saved[i]
		if r.InFlight {
			continue
		}
		if pick == nil || r.Depth < pick.Depth || (r.Depth == pick.Depth && newer(r.Time, r.Pid, pick.Time, pick.Pid)) {
			pick = r
		}
	}
	var best *persist.ResumeRecord
	var bestCmd []string
	for _, r := range []*persist.ResumeRecord{pick} {
		if r == nil {
			continue
		}
		in := ResumeInput{Reported: r.Argv, Launch: r.Launch, ProgramPath: r.ProgramPath, Cwd: r.Cwd, Home: home, Wrapped: r.Wrapped}
		var d ResumeDecision
		switch {
		case r.Detected:
			d, _ = s.policy().Detect(in)
		case len(r.Command) > 0:
			// The command trusted when saved, judged by today's rules.
			d = s.policy().Recheck(ResumeInput{Reported: r.Command, Cwd: r.Cwd, Home: home})
		default:
			continue // not trusted when saved: never resumed
		}
		if !d.Trusted || len(d.Command) == 0 {
			continue
		}
		best, bestCmd = r, d.Command
	}
	if best == nil {
		return nil
	}
	if shellKind(shell) == "" {
		s.log.Info("not resuming: shell cannot start programs", "shell", filepath.Base(shell))
		return nil
	}
	cmd, err := resume.BuildCommand(resume.Record{Pid: best.Pid, Time: best.Time, Argv: bestCmd, Cwd: best.Cwd, UID: best.UID},
		resume.RestoreEnv{UID: os.Getuid(), Env: os.Environ(), FallbackDir: home})
	if err != nil {
		s.log.Info("not resuming", "program", filepath.Base(bestCmd[0]), "err", err)
		return nil
	}
	path := cmd.Args[0]
	if !filepath.IsAbs(path) {
		pinned := best.RestartPath
		if pinned == "" {
			pinned = best.ProgramPath
		} // older snapshots recorded just the executable
		if !filepath.IsAbs(pinned) || filepath.Base(pinned) != path {
			s.log.Info("not resuming: no saved file for program", "program", path)
			return nil
		}
		path = pinned
	}
	if !isExecutable(path) {
		s.log.Info("not resuming: program file missing", "program", filepath.Base(path))
		return nil
	}
	args := append([]string{path}, cmd.Args[1:]...)
	// The in-flight mark is persisted before the attempt.
	st := t.rs()
	st.mu.Lock()
	st.store.Load([]resume.Record{{Pid: best.Pid, Time: best.Time, Argv: bestCmd, Cwd: best.Cwd, UID: best.UID}})
	st.store.Begin(best.Pid)
	st.meta[best.Pid] = &resumeMeta{ownerName: best.OwnerName, launch: best.Launch, programPath: best.ProgramPath,
		decision: ResumeDecision{Trusted: true, Command: bestCmd, RestartPath: path}}
	st.mu.Unlock()
	return &pendingResume{t: t, pid: best.Pid, args: args}
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

// startResumes runs the chosen programs through each block's shell, after
// the in-flight marks were saved. The attempt consumes the record: a
// resumed program that still wants to come back reports again.
func (s *Server) startResumes(list []*pendingResume) {
	for _, p := range list {
		line := shellLine(p.t.shellKind, p.args)
		s.log.Info("resuming saved program", "program", filepath.Base(p.args[0]))
		_, _ = p.t.write([]byte(line + "\r"))
		st := p.t.rs()
		st.mu.Lock()
		st.store.Clear(p.pid)
		delete(st.meta, p.pid)
		st.mu.Unlock()
	}
	if len(list) > 0 {
		s.requestSave()
	}
}

// shellLine quotes argv for the shell kind (RESUME-SRV-004).
func shellLine(kind string, argv []string) string {
	if kind == "powershell" || kind == "cmd" {
		return windowsShellLine(kind, argv)
	}
	if kind == "nu" {
		return "^" + nuWords(argv)
	}
	q := make([]string, len(argv))
	for i, a := range argv {
		if kind == "fish" {
			a = strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(a)
			q[i] = "'" + a + "'"
		} else {
			q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(q, " ")
}

// newer orders reports newest first; for the same second the later pid
// wins, as it most likely reported last.
func newer(at int64, pid int, bt int64, bpid int) bool {
	if at != bt {
		return at > bt
	}
	return pid > bpid
}

// launchPath returns a non-nil search list even when the process had no
// PATH. A nil list is reserved for an offline rule recheck.
func launchPath(env []byte) []string {
	for len(env) > 0 {
		item, rest, _ := bytes.Cut(env, []byte{0})
		if v, ok := bytes.CutPrefix(item, []byte("PATH=")); ok && len(v) > 0 {
			return filepath.SplitList(string(v))
		}
		env = rest
	}
	return []string{}
}
