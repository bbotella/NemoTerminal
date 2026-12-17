// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command spectrace checks traceability between the specs and the tests
// (validation.md §5).
//
// It collects every requirement defined in spec/ (a markdown heading such as
// "### EVT-WAIT-001: title", with the Status, Source and Verification lines
// that follow it) and every citation in tests ("// covers: ID, ID" in
// *_test.go files and "# covers: ID ..." in spec/behavior/*.txtar). It then
// reports, per feature or protocol file, which requirements are covered,
// which are not, and which cited IDs are not defined anywhere.
//
//	spectrace                 # markdown report on stdout
//	spectrace -json           # the same report as JSON
//	spectrace -o spec/TRACE.md
//	spectrace -check          # exit 1 on cited-but-undefined or duplicate IDs
//	spectrace -check -strict  # also exit 1 on any uncovered requirement
//
// Requirements with "Verification: manual" or "Status: withdrawn" are not
// counted for coverage. With -check, uncovered requirements only warn, unless
// their status is approved or later (validation.md §5) or -strict is given.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Requirement is one requirement defined in spec/.
type Requirement struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	File         string   `json:"file"`
	Line         int      `json:"line"`
	Group        string   `json:"group"`
	Status       string   `json:"status,omitempty"`
	Source       string   `json:"source,omitempty"`
	Verification string   `json:"verification,omitempty"`
	CoveredBy    []string `json:"covered_by,omitempty"`
}

// Citation is one test reference to a requirement ID.
type Citation struct {
	ID   string `json:"id"`
	File string `json:"file"`
	Line int    `json:"line"`
}

// idPattern matches a requirement ID: an area, one or more topic parts and a
// three-digit number, e.g. OSC7501-PARSE-003 or TREE-M-CREATE-001.
const idPattern = `[A-Z][A-Z0-9]*(?:-[A-Z0-9]+)+-[0-9]{3}`

var (
	idRe      = regexp.MustCompile(`\b` + idPattern + `\b`)
	headingRe = regexp.MustCompile(`^#{2,4}\s+(` + idPattern + `)\b\s*(?::|—|–|-)?\s*(.*)$`)
	anyHeadRe = regexp.MustCompile(`^#{1,6}\s`)
	fieldRe   = regexp.MustCompile(`^(Status|Source|Verification):\s*(.*)$`)
	fenceRe   = regexp.MustCompile("^\\s*(```|~~~)")
	goCiteRe  = regexp.MustCompile(`^\s*//\s*covers:(.*)$`)
	txtCiteRe = regexp.MustCompile(`^\s*#\s*covers:(.*)$`)
)

// firstWord returns the lower-cased first word of a field value, without
// trailing punctuation ("draft. Implemented by ..." gives "draft").
func firstWord(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " \t,;"); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(strings.TrimRight(s, ".:"))
}

// ParseSpec reads requirement definitions from one markdown file. A Status
// line that appears before the first requirement applies to every
// requirement in the file that has no Status line of its own.
func ParseSpec(r io.Reader, file, group string) ([]Requirement, error) {
	var (
		reqs       []Requirement
		cur        *Requirement
		fileStatus string
		inFence    bool
		n          int
	)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		n++
		line := sc.Text()
		if fenceRe.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			reqs = append(reqs, Requirement{ID: m[1], Title: strings.TrimSpace(m[2]), File: file, Line: n, Group: group})
			cur = &reqs[len(reqs)-1]
			continue
		}
		if anyHeadRe.MatchString(line) {
			cur = nil
			continue
		}
		m := fieldRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		if cur == nil {
			if m[1] == "Status" && len(reqs) == 0 && fileStatus == "" {
				fileStatus = firstWord(m[2])
			}
			continue
		}
		switch m[1] {
		case "Status":
			cur.Status = firstWord(m[2])
		case "Source":
			cur.Source = firstWord(m[2])
		case "Verification":
			cur.Verification = firstWord(m[2])
		}
	}
	for i := range reqs {
		if reqs[i].Status == "" {
			reqs[i].Status = fileStatus
		}
	}
	return reqs, sc.Err()
}

// ParseCitations reads "covers:" lines from a Go test file (txtar false) or a
// testscript file (txtar true).
func ParseCitations(r io.Reader, file string, txtar bool) ([]Citation, error) {
	re := goCiteRe
	if txtar {
		re = txtCiteRe
	}
	var out []Citation
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		m := re.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		for _, id := range idRe.FindAllString(m[1], -1) {
			out = append(out, Citation{ID: id, File: file, Line: n})
		}
	}
	return out, sc.Err()
}

// groupOf names the report section for a spec file, relative to spec/:
// features/NNN-name/x.md gives "features/NNN-name", protocols/x.md gives
// "protocols/x", and anything else its path without ".md".
func groupOf(rel string) string {
	rel = filepath.ToSlash(rel)
	parts := strings.Split(rel, "/")
	if len(parts) >= 3 && parts[0] == "features" {
		return parts[0] + "/" + parts[1]
	}
	return strings.TrimSuffix(rel, ".md")
}

// Collect walks the repository at root.
func Collect(root string) ([]Requirement, []Citation, error) {
	var reqs []Requirement
	var cites []Citation
	specDir := filepath.Join(root, "spec")
	err := filepath.WalkDir(specDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(specDir, p)
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		relRoot, _ := filepath.Rel(root, p)
		rs, err := ParseSpec(f, filepath.ToSlash(relRoot), groupOf(rel))
		reqs = append(reqs, rs...)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "research") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		var txtar bool
		switch {
		case strings.HasSuffix(name, "_test.go"):
		case strings.HasSuffix(name, ".txtar") && strings.HasPrefix(rel, "spec/behavior/"):
			txtar = true
		default:
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		cs, err := ParseCitations(f, rel, txtar)
		cites = append(cites, cs...)
		return err
	})
	return reqs, cites, err
}

// GroupReport is the coverage of one spec file or feature.
type GroupReport struct {
	Group     string   `json:"group"`
	Total     int      `json:"total"`
	Covered   []string `json:"covered"`
	Uncovered []string `json:"uncovered"`
	Manual    []string `json:"manual"`
	Withdrawn []string `json:"withdrawn,omitempty"`
}

// Report is the whole traceability result.
type Report struct {
	Groups       []GroupReport `json:"groups"`
	Requirements []Requirement `json:"requirements"`
	Undefined    []Citation    `json:"undefined"`
	Duplicates   []Requirement `json:"duplicates"`
	// Blocking lists uncovered requirements whose status is approved or later.
	Blocking []string `json:"blocking"`
}

// Build cross-references requirements and citations.
func Build(reqs []Requirement, cites []Citation) Report {
	var rep Report
	byID := map[string]int{}
	var defs []Requirement
	for _, r := range reqs {
		if _, dup := byID[r.ID]; dup {
			rep.Duplicates = append(rep.Duplicates, r)
			continue
		}
		byID[r.ID] = len(defs)
		defs = append(defs, r)
	}
	for _, c := range cites {
		i, ok := byID[c.ID]
		if !ok {
			rep.Undefined = append(rep.Undefined, c)
			continue
		}
		loc := fmt.Sprintf("%s:%d", c.File, c.Line)
		if cb := defs[i].CoveredBy; len(cb) == 0 || cb[len(cb)-1] != loc {
			defs[i].CoveredBy = append(defs[i].CoveredBy, loc)
		}
	}
	groups := map[string]*GroupReport{}
	var order []string
	for _, r := range defs {
		g := groups[r.Group]
		if g == nil {
			g = &GroupReport{Group: r.Group, Covered: []string{}, Uncovered: []string{}, Manual: []string{}}
			groups[r.Group] = g
			order = append(order, r.Group)
		}
		g.Total++
		switch {
		case r.Status == "withdrawn":
			g.Withdrawn = append(g.Withdrawn, r.ID)
		case r.Verification == "manual":
			g.Manual = append(g.Manual, r.ID)
		case len(r.CoveredBy) > 0:
			g.Covered = append(g.Covered, r.ID)
		default:
			g.Uncovered = append(g.Uncovered, r.ID)
			switch r.Status {
			case "approved", "implemented", "verified":
				rep.Blocking = append(rep.Blocking, r.ID)
			}
		}
	}
	sort.Strings(order)
	for _, name := range order {
		rep.Groups = append(rep.Groups, *groups[name])
	}
	rep.Requirements = defs
	sort.Slice(rep.Undefined, func(i, j int) bool {
		a, b := rep.Undefined[i], rep.Undefined[j]
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	if rep.Undefined == nil {
		rep.Undefined = []Citation{}
	}
	if rep.Duplicates == nil {
		rep.Duplicates = []Requirement{}
	}
	if rep.Blocking == nil {
		rep.Blocking = []string{}
	}
	return rep
}

// Markdown writes the report as a markdown document.
func (rep Report) Markdown(w io.Writer) {
	fmt.Fprintln(w, "# Requirement traceability")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Generated by `go run ./tools/spectrace`. Do not edit by hand.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Spec | Requirements | Covered | Uncovered | Manual | Withdrawn |")
	fmt.Fprintln(w, "|---|---:|---:|---:|---:|---:|")
	var t GroupReport
	for _, g := range rep.Groups {
		fmt.Fprintf(w, "| `%s` | %d | %d | %d | %d | %d |\n", g.Group, g.Total, len(g.Covered), len(g.Uncovered), len(g.Manual), len(g.Withdrawn))
		t.Total += g.Total
		t.Covered = append(t.Covered, g.Covered...)
		t.Uncovered = append(t.Uncovered, g.Uncovered...)
		t.Manual = append(t.Manual, g.Manual...)
		t.Withdrawn = append(t.Withdrawn, g.Withdrawn...)
	}
	fmt.Fprintf(w, "| **total** | %d | %d | %d | %d | %d |\n", t.Total, len(t.Covered), len(t.Uncovered), len(t.Manual), len(t.Withdrawn))

	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Cited but undefined")
	if len(rep.Undefined) == 0 {
		fmt.Fprintln(w, "\nNone.")
	} else {
		fmt.Fprintln(w)
		for _, c := range rep.Undefined {
			fmt.Fprintf(w, "- `%s` at %s:%d\n", c.ID, c.File, c.Line)
		}
	}
	if len(rep.Duplicates) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "## Defined more than once")
		fmt.Fprintln(w)
		for _, r := range rep.Duplicates {
			fmt.Fprintf(w, "- `%s` again at %s:%d\n", r.ID, r.File, r.Line)
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Uncovered")
	none := true
	for _, g := range rep.Groups {
		if len(g.Uncovered) == 0 {
			continue
		}
		none = false
		fmt.Fprintf(w, "\n### %s\n\n", g.Group)
		for _, id := range g.Uncovered {
			fmt.Fprintf(w, "- `%s`\n", id)
		}
	}
	if none {
		fmt.Fprintln(w, "\nNone.")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Requirements")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| ID | Status | Verification | Covered by |")
	fmt.Fprintln(w, "|---|---|---|---|")
	for _, r := range rep.Requirements {
		cov := strings.Join(r.CoveredBy, "<br>")
		if cov == "" {
			cov = "—"
		}
		fmt.Fprintf(w, "| `%s` | %s | %s | %s |\n", r.ID, r.Status, r.Verification, cov)
	}
}

// findRoot walks up from dir to the directory holding go.mod.
func findRoot(dir string) (string, error) {
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod found; pass -root")
		}
		dir = parent
	}
}

func run(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("spectrace", flag.ContinueOnError)
	fl.SetOutput(stderr)
	root := fl.String("root", "", "repository root (default: the directory holding go.mod)")
	asJSON := fl.Bool("json", false, "print the report as JSON")
	out := fl.String("o", "", "write the report to `FILE` instead of stdout")
	check := fl.Bool("check", false, "exit 1 if a test cites an undefined ID or an ID is defined twice")
	strict := fl.Bool("strict", false, "with -check, also exit 1 if any requirement is uncovered")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if *root == "" {
		wd, _ := os.Getwd()
		r, err := findRoot(wd)
		if err != nil {
			fmt.Fprintln(stderr, "spectrace:", err)
			return 2
		}
		*root = r
	}
	reqs, cites, err := Collect(*root)
	if err != nil {
		fmt.Fprintln(stderr, "spectrace:", err)
		return 1
	}
	rep := Build(reqs, cites)

	w := stdout
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			fmt.Fprintln(stderr, "spectrace:", err)
			return 1
		}
		defer f.Close()
		w = f
	}
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintln(stderr, "spectrace:", err)
			return 1
		}
	} else {
		rep.Markdown(w)
	}

	if !*check {
		return 0
	}
	fail := false
	for _, c := range rep.Undefined {
		fmt.Fprintf(stderr, "error: %s:%d cites undefined %s\n", c.File, c.Line, c.ID)
		fail = true
	}
	for _, r := range rep.Duplicates {
		fmt.Fprintf(stderr, "error: %s:%d defines %s again\n", r.File, r.Line, r.ID)
		fail = true
	}
	blocking := map[string]bool{}
	for _, id := range rep.Blocking {
		blocking[id] = true
	}
	for _, g := range rep.Groups {
		for _, id := range g.Uncovered {
			level := "warning"
			if *strict || blocking[id] {
				level = "error"
				fail = true
			}
			fmt.Fprintf(stderr, "%s: %s (%s) has no covering test\n", level, id, g.Group)
		}
	}
	if fail {
		return 1
	}
	return 0
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
