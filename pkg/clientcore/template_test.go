// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// decl is a declaration as the Lua side hands it over: JSON-like values,
// a mixed table becoming an object keyed "1", "2"...
func decl(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// covers: TUI-TPL-001
func TestParseTemplate(t *testing.T) {
	tab, err := ParseTemplate(decl(t, `{"name":"dev","description":"Edit and run","label":"{dir}",
		"args":{"dir":"/src","1":"branch","port":{"default":"8080","description":"where"}},
		"layout":{"split":"right","ratio":0.6,
			"1":{"command":["nvim","."],"cwd":"{dir}","label":"editor","env":{"BRANCH":"{branch}"}},
			"2":{"split":"down","1":"make watch","2":{},"3":{"command":"tail -f log"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if tab.Session || len(tab.Windows) != 1 || tab.Windows[0].Label != "{dir}" {
		t.Errorf("tab: %+v", tab)
	}
	wantArgs := []TemplateArg{{Name: "branch", Required: true}, {Name: "dir", Default: "/src"}, {Name: "port", Default: "8080", Description: "where"}}
	if !reflect.DeepEqual(tab.Args, wantArgs) {
		t.Errorf("args %+v", tab.Args)
	}
	root := tab.Windows[0].Layout
	if root.Split != "right" || root.Ratio != 0.6 || len(root.Children) != 2 || len(root.Children[1].Children) != 3 {
		t.Fatalf("layout %+v", root)
	}
	if p := root.Children[1].Children[0]; !reflect.DeepEqual(p.Command, []string{"/bin/sh", "-c", "make watch"}) {
		t.Errorf("a command line runs through sh: %q", p.Command)
	}
	if n := len(root.Panes(nil)); n != 4 {
		t.Errorf("%d panes", n)
	}

	sess, err := ParseTemplate(decl(t, `{"name":"proj","label":"proj","windows":[
		{"label":"code","layout":{"command":"nvim"}},
		{"split":"right","1":{},"2":{}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !sess.Session || len(sess.Windows) != 2 || sess.Windows[0].Label != "code" || sess.Windows[1].Layout.Split != "right" {
		t.Errorf("session: %+v", sess)
	}
}

func TestParseTemplateErrors(t *testing.T) {
	for in, want := range map[string]string{
		`"x"`:                        "a template is a table",
		`{"layout":{}}`:              "needs a name",
		`{"name":"a b","layout":{}}`: `template name "a b"`,
		`{"name":"t"}`:               "give layout (a tab) or windows",
		`{"name":"t","layout":{},"windows":[{}]}`:                                  "not both",
		`{"name":"t","layout":{"split":"left","1":{},"2":{}}}`:                     `split is "right" or "down"`,
		`{"name":"t","layout":{"split":"right","1":{}}}`:                           "two or more panes",
		`{"name":"t","layout":{"split":"right","ratio":0.5,"1":{},"2":{},"3":{}}}`: "ratio is for a split of two",
		`{"name":"t","layout":{"split":"right","ratio":2,"1":{},"2":{}}}`:          "ratio is a number between 0 and 1",
		`{"name":"t","layout":{"cmd":"x"}}`:                                        `a pane has no field "cmd"`,
		`{"name":"t","layout":[{},{}]}`:                                            "a split needs split",
		`{"name":"t","layout":{"cwd":"{nope}"}}`:                                   "{nope} is not one of the template's arguments",
		`{"name":"t","args":{"a":true},"layout":{}}`:                               "args.a should be its default",
		`{"name":"t","layout":{},"colour":"red"}`:                                  `unknown field "colour"`,
		`{"name":"t","windows":[]}`:                                                "windows is empty",
		`{"name":"t","windows":[{"label":"x","layout":{},"size":3}]}`:              `a window has label and layout, not "size"`,
	} {
		_, err := ParseTemplate(decl(t, in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

func TestTemplateExpand(t *testing.T) {
	tpl, err := ParseTemplate(decl(t, `{"name":"dev","label":"{dir}","args":{"dir":"/src","1":"branch"},
		"layout":{"cwd":"{dir}/{branch}","label":"{{literal}}","env":{"B":"{branch}"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if m := tpl.Missing(nil); len(m) != 1 || m[0].Name != "branch" {
		t.Errorf("missing %+v", m)
	}
	if _, err := tpl.Expand(nil); err == nil || !strings.Contains(err.Error(), "needs the argument branch") {
		t.Errorf("missing argument: %v", err)
	}
	if _, err := tpl.Expand(map[string]string{"branch": "x", "other": "y"}); err == nil || !strings.Contains(err.Error(), "takes no argument other") {
		t.Errorf("unknown argument: %v", err)
	}
	e, err := tpl.Expand(map[string]string{"branch": "main"})
	if err != nil {
		t.Fatal(err)
	}
	p := e.Windows[0].Layout
	if p.Cwd != "/src/main" || p.Label != "{literal}" || p.Env["B"] != "main" || e.Label != "/src" {
		t.Errorf("expanded %+v", e)
	}
	// The template itself is untouched.
	if tpl.Windows[0].Layout.Cwd != "{dir}/{branch}" {
		t.Error("Expand changed the template")
	}
}

func TestTemplateLayout(t *testing.T) {
	tpl, err := ParseTemplate(decl(t, `{"name":"t","layout":{"split":"down","1":{"command":["a"],"label":"A"},"2":{"cwd":"/tmp"},"3":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(tpl.Windows[0].Layout.Layout())
	want := `{"split":{"after":{"split":{"after":{"block":{"flavor":"com.superlogical.terminal.shell","options":{}}},` +
		`"before":{"block":{"flavor":"com.superlogical.terminal.shell","options":{"cwd":"/tmp"}}},"direction":"vertical","ratio":0.5}},` +
		`"before":{"block":{"flavor":"com.superlogical.terminal.shell","label":"A","options":{"command":["a"]}}},` +
		`"direction":"vertical","ratio":0.3333333333333333}}`
	if string(got) != want {
		t.Errorf("layout\n%s\nwant\n%s", got, want)
	}
}

type fakeCaller struct {
	calls []string
	reply map[string]string
}

func (f *fakeCaller) Call(_ context.Context, method string, payload, out any) error {
	b, _ := json.Marshal(payload)
	f.calls = append(f.calls, method+" "+string(b))
	if r, ok := f.reply[method]; ok && out != nil {
		return json.Unmarshal([]byte(r), out)
	}
	return nil
}

// covers: TUI-TPL-002
func TestTemplateCreate(t *testing.T) {
	tpl, err := ParseTemplate(decl(t, `{"name":"p","label":"proj","windows":[{"label":"one","layout":{}},{"layout":{}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCaller{reply: map[string]string{"session.create": `{"session_id":"s1"}`, "session.new_window": `{"window_id":"w"}`}}
	sid, err := CreateSession(context.Background(), f, tpl, "")
	if err != nil || sid != "s1" {
		t.Fatalf("%q %v", sid, err)
	}
	if !strings.Contains(f.calls[0], `"label":"proj"`) || !strings.Contains(f.calls[0], `"window_label":"one"`) {
		t.Errorf("create: %s", f.calls[0])
	}
	f.calls = nil
	ids, err := NewTabs(context.Background(), f, "s1", tpl)
	if err != nil || len(ids) != 2 {
		t.Fatalf("%v %v", ids, err)
	}
	if !strings.Contains(f.calls[0], `"focus":true`) || !strings.Contains(f.calls[1], `"focus":false`) {
		t.Errorf("new tabs: %q", f.calls)
	}
}

func TestMergeTemplates(t *testing.T) {
	got := MergeTemplates([]Template{{Name: "b"}, {Name: "dev", Description: "mine"}},
		[]Template{{Name: "dev", Description: "theirs"}, {Name: "a"}})
	var names []string
	for _, x := range got {
		names = append(names, x.Name+":"+x.Source)
	}
	if strings.Join(names, " ") != "a:server b:client dev:client" {
		t.Errorf("%v", names)
	}
	if d, _ := FindTemplate(got, "dev"); d.Description != "mine" {
		t.Errorf("the client's should win: %+v", d)
	}
}

// covers: TUI-TPL-003
func TestMatchPanes(t *testing.T) {
	tpl, err := ParseTemplate(decl(t, `{"name":"t","layout":{"split":"right","1":{"label":"logs"},"2":{"label":"editor"},"3":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	tw := tpl.Windows[0]
	// By label first (editor, logs), then in order (b1 for the third).
	match, extra := MatchPanes(tw, []Pane{{"b1", "shell"}, {"b2", "editor"}, {"b3", "logs"}, {"b4", "x"}})
	if strings.Join(match, ",") != "b3,b2,b1" || strings.Join(extra, ",") != "b4" {
		t.Errorf("match %v extra %v", match, extra)
	}
	// Fewer panes than the template: the rest are made.
	match, extra = MatchPanes(tw, []Pane{{"b1", ""}})
	if strings.Join(match, ",") != "b1,," || len(extra) != 0 {
		t.Errorf("match %q extra %v", match, extra)
	}

	// editor is b1 by label; logs, which no pane has, takes b2 in order,
	// and the third b3; b4 is kept at the right, a quarter of the width.
	got, _ := json.Marshal(ApplyLayout(tw, []Pane{{"b1", "editor"}, {"b2", ""}, {"b3", ""}, {"b4", ""}}, false))
	want := `{"split":{"after":{"block_id":"b4"},"before":{"split":{"after":{"split":{"after":{"block_id":"b3"},` +
		`"before":{"block_id":"b1"},"direction":"horizontal","ratio":0.5}},"before":{"block_id":"b2"},` +
		`"direction":"horizontal","ratio":0.3333333333333333}},"direction":"horizontal","ratio":0.75}}`
	if string(got) != want {
		t.Errorf("layout\n%s\nwant\n%s", got, want)
	}
	closed, _ := json.Marshal(ApplyLayout(tw, []Pane{{"b1", "editor"}, {"b2", ""}, {"b3", ""}, {"b4", ""}}, true))
	f := &fakeCaller{}
	if err := ApplyToWindow(context.Background(), f, "s", "w", tw, []Pane{{"b1", "editor"}, {"b2", ""}, {"b3", ""}, {"b4", ""}}, true); err != nil || !strings.Contains(f.calls[0], `"close_blocks":["b4"]`) {
		t.Errorf("close_extra names the panes it closes: %v %v", f.calls, err)
	}
	if strings.Contains(string(closed), "b4") {
		t.Errorf("close_extra kept it: %s", closed)
	}
	// A pane the window lacks is made with its command.
	made, _ := json.Marshal(ApplyLayout(tw, []Pane{{"b1", "editor"}}, false))
	if !strings.Contains(string(made), `"label":"logs"`) || strings.Count(string(made), `"block":`) != 2 {
		t.Errorf("new panes: %s", made)
	}
}

// A session template goes window by window: by label, then in order; a
// template window left over opens as a new tab.
//
// covers: TUI-TPL-003
func TestApplyToSession(t *testing.T) {
	tpl, err := ParseTemplate(decl(t, `{"name":"s","windows":[{"label":"logs","layout":{}},{"label":"code","layout":{}},{"label":"extra","layout":{}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	win := func(id, label, block string) ViewWindow {
		return ViewWindow{WindowID: id, Label: label, Layers: []ViewLayer{{Kind: "tiled", Layout: &Node{BlockID: block}, Blocks: []ViewBlock{{BlockID: block}}}}}
	}
	v := View{SessionID: "s1", Windows: []ViewWindow{win("w1", "code", "b1"), win("w2", "x", "b2")}}
	f := &fakeCaller{reply: map[string]string{"session.new_window": `{"window_id":"w3"}`}}
	if err := ApplyToSession(context.Background(), f, v, tpl, false); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range f.calls {
		m, rest, _ := strings.Cut(c, " ")
		var p map[string]any
		_ = json.Unmarshal([]byte(rest), &p)
		got = append(got, fmt.Sprintf("%s %v %v", m, p["window_id"], p["label"]))
	}
	want := []string{
		"nemo.window.apply_layout w2 <nil>", "session.set_window_label w2 logs", // logs: no tab has it, takes w2
		"nemo.window.apply_layout w1 <nil>", "session.set_window_label w1 code", // code: by label
		"session.new_window <nil> <nil>", // extra: a new tab
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An argument goes into a command line quoted: one word, whatever it
// holds; elsewhere it goes in as it is.
//
// covers: TUI-TPL-001
func TestTemplateShellQuoting(t *testing.T) {
	tpl, err := ParseTemplate(decl(t, `{"name":"q","args":{"dir":"."},"layout":{"command":"ls {dir} && echo {{x}}","cwd":"{dir}","label":"{dir}"}}`))
	if err != nil {
		t.Fatal(err)
	}
	e, err := tpl.Expand(map[string]string{"dir": "a b'; rm -rf x"})
	if err != nil {
		t.Fatal(err)
	}
	n := e.Windows[0].Layout
	if want := `ls 'a b'\''; rm -rf x' && echo {x}`; n.Command[2] != want {
		t.Errorf("command %q, want %q", n.Command[2], want)
	}
	if n.Cwd != "a b'; rm -rf x" || n.Label != n.Cwd {
		t.Errorf("cwd %q label %q", n.Cwd, n.Label)
	}
	out, err := exec.Command(n.Command[0], n.Command[1], "printf '%s|' "+strings.TrimPrefix(n.Command[2][:strings.Index(n.Command[2], " &&")], "ls ")).Output()
	if err != nil || string(out) != "a b'; rm -rf x|" {
		t.Errorf("sh reads it as %q (%v)", out, err)
	}
}
