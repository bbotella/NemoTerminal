// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// cov turns the placeholder "COV:" into the citation keyword. Fixtures use
// the placeholder so that spectrace, run on this repository, does not read
// them as citations of this file.
func cov(s string) string { return strings.ReplaceAll(s, "COV:", "cov"+"ers:") }

const specFixture = "# 099: example\n" +
	"\n" +
	"Status: draft. Source: rex-observed unless stated.\n" +
	"\n" +
	"```markdown\n" +
	"### FAKE-CODE-001 — inside a fence, ignored\n" +
	"Verification: unit\n" +
	"```\n" +
	"\n" +
	"### EX-ONE-001: First thing\n" +
	"Verification: unit\n" +
	"Text that mentions EX-TWO-002 does not define it.\n" +
	"\n" +
	"### EX-TWO-002 — Second thing\n" +
	"Status: approved\n" +
	"Source: nemo-choice\n" +
	"Verification: manual\n" +
	"\n" +
	"## Notes\n" +
	"Verification: diff\n" +
	"\n" +
	"## EX-M-LONG-003: Four-part ID at level two\n" +
	"Status: Withdrawn.\n" +
	"Verification: conformance\n"

func TestParseSpec(t *testing.T) {
	got, err := ParseSpec(strings.NewReader(specFixture), "spec/features/099-ex/spec.md", "features/099-ex")
	if err != nil {
		t.Fatal(err)
	}
	want := []Requirement{
		{ID: "EX-ONE-001", Title: "First thing", File: "spec/features/099-ex/spec.md", Line: 10, Group: "features/099-ex", Status: "draft", Verification: "unit"},
		{ID: "EX-TWO-002", Title: "Second thing", File: "spec/features/099-ex/spec.md", Line: 14, Group: "features/099-ex", Status: "approved", Source: "nemo-choice", Verification: "manual"},
		{ID: "EX-M-LONG-003", Title: "Four-part ID at level two", File: "spec/features/099-ex/spec.md", Line: 22, Group: "features/099-ex", Status: "withdrawn", Verification: "conformance"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseSpecNotAHeading(t *testing.T) {
	src := "Some text EX-ONE-001 here.\n#### EX-ONE-01: too short\n##### EX-ONE-001: too deep\n"
	got, err := ParseSpec(strings.NewReader(src), "f.md", "f")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %+v, want none", got)
	}
}

func TestParseCitations(t *testing.T) {
	goSrc := cov("package x\n" +
		"// COV: EX-ONE-001, EX-TWO-002\n" +
		"\t\t// COV: EX-M-LONG-003 (with a note about EX-ONE-001)\n" +
		"// mentions EX-NOPE-009 without the keyword\n" +
		"//COV: EX-ONE-001 EX-ONE-004\n" +
		"x := \"COV: EX-STR-001\"\n")
	got, err := ParseCitations(strings.NewReader(goSrc), "a_test.go", false)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	want := []string{"EX-ONE-001", "EX-TWO-002", "EX-M-LONG-003", "EX-ONE-001", "EX-ONE-001", "EX-ONE-004"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}
	if got[2].Line != 3 {
		t.Fatalf("line = %d, want 3", got[2].Line)
	}

	txt := cov("# COV: EX-ONE-001 EX-TWO-002\nexec nemo ls\n// COV: EX-GO-001\n")
	got, err = ParseCitations(strings.NewReader(txt), "spec/behavior/a.txtar", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "EX-ONE-001" || got[1].ID != "EX-TWO-002" || got[1].Line != 1 {
		t.Fatalf("txtar citations = %+v", got)
	}
}

func TestGroupOf(t *testing.T) {
	for in, want := range map[string]string{
		"features/008-events-wait/spec.md": "features/008-events-wait",
		"protocols/osc7501.md":             "protocols/osc7501",
		"architecture.md":                  "architecture",
	} {
		if got := groupOf(in); got != want {
			t.Errorf("groupOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuild(t *testing.T) {
	reqs, err := ParseSpec(strings.NewReader(specFixture), "s.md", "g")
	if err != nil {
		t.Fatal(err)
	}
	reqs = append(reqs,
		Requirement{ID: "EX-THREE-003", Group: "g", Status: "implemented", Verification: "unit"},
		Requirement{ID: "EX-ONE-001", Group: "h", File: "other.md", Line: 7},
	)
	cites := []Citation{
		{ID: "EX-TWO-002", File: "a_test.go", Line: 1},
		{ID: "EX-GONE-001", File: "b_test.go", Line: 2},
	}
	rep := Build(reqs, cites)
	if len(rep.Groups) != 1 {
		t.Fatalf("groups = %+v", rep.Groups)
	}
	g := rep.Groups[0]
	if g.Total != 4 || len(g.Covered) != 0 ||
		!reflect.DeepEqual(g.Uncovered, []string{"EX-ONE-001", "EX-THREE-003"}) ||
		!reflect.DeepEqual(g.Manual, []string{"EX-TWO-002"}) ||
		!reflect.DeepEqual(g.Withdrawn, []string{"EX-M-LONG-003"}) {
		t.Fatalf("group = %+v", g)
	}
	if len(rep.Undefined) != 1 || rep.Undefined[0].ID != "EX-GONE-001" {
		t.Fatalf("undefined = %+v", rep.Undefined)
	}
	if len(rep.Duplicates) != 1 || rep.Duplicates[0].File != "other.md" {
		t.Fatalf("duplicates = %+v", rep.Duplicates)
	}
	if !reflect.DeepEqual(rep.Blocking, []string{"EX-THREE-003"}) {
		t.Fatalf("blocking = %v", rep.Blocking)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunCheck(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module x\n")
	writeFile(t, filepath.Join(root, "spec/features/099-ex/spec.md"), specFixture)
	writeFile(t, filepath.Join(root, "spec/behavior/a.txtar"), cov("# COV: EX-ONE-001\n"))
	writeFile(t, filepath.Join(root, "pkg/a_test.go"), cov("package pkg\n// COV: EX-ONE-001\n"))
	writeFile(t, filepath.Join(root, "research/x_test.go"), cov("// COV: EX-SKIP-001\n"))

	var out, errb bytes.Buffer
	if code := run([]string{"-root", root, "-check"}, &out, &errb); code != 0 {
		t.Fatalf("check exit %d, stderr:\n%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "| `features/099-ex` | 3 | 1 | 0 | 1 | 1 |") {
		t.Fatalf("markdown summary missing:\n%s", out.String())
	}

	out.Reset()
	if code := run([]string{"-root", root, "-json"}, &out, &errb); code != 0 {
		t.Fatalf("json exit %d", code)
	}
	var rep Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if got := rep.Requirements[0].CoveredBy; !reflect.DeepEqual(got, []string{"pkg/a_test.go:2", "spec/behavior/a.txtar:1"}) {
		t.Fatalf("covered_by = %v", got)
	}

	// An undefined citation fails -check; an uncovered draft only fails -strict.
	writeFile(t, filepath.Join(root, "pkg/b_test.go"), cov("package pkg\n// COV: EX-NONE-001\n"))
	errb.Reset()
	if code := run([]string{"-root", root, "-check"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "cites undefined EX-NONE-001") {
		t.Fatalf("exit %d, stderr:\n%s", code, errb.String())
	}
	os.Remove(filepath.Join(root, "pkg/b_test.go"))
	writeFile(t, filepath.Join(root, "spec/protocols/p.md"), "### EX-P-001: uncovered\nVerification: unit\n")
	errb.Reset()
	if code := run([]string{"-root", root, "-check"}, &out, &errb); code != 0 || !strings.Contains(errb.String(), "warning: EX-P-001") {
		t.Fatalf("exit %d, stderr:\n%s", code, errb.String())
	}
	if code := run([]string{"-root", root, "-check", "-strict"}, &out, &errb); code != 1 {
		t.Fatalf("strict exit %d", code)
	}
}
