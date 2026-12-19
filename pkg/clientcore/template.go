// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Templates (TUI-TPL-001) describe a tab or a whole session. The client
// file and init.lua write them as Lua tables, which come here as JSON-like
// values (maps, slices, strings, numbers) for ParseTemplate; the server
// sends them to clients as Template's own JSON.

// ShellFlavor is the block flavor a template's panes are.
const ShellFlavor = "com.superlogical.terminal.shell"

// Template is a tab or session template.
type Template struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Source is where it was declared: "client" or "server". It is set by
	// whoever reads the templates, not by the declaration.
	Source string        `json:"source,omitempty"`
	Args   []TemplateArg `json:"args,omitempty"`
	// Session marks a session template; a tab template has one window.
	Session bool `json:"session,omitempty"`
	// Label is the session's label (session templates) or the tab's.
	Label   string           `json:"label,omitempty"`
	Windows []TemplateWindow `json:"windows"`
}

// TemplateArg is an argument the template's fields use as {name}.
type TemplateArg struct {
	Name        string `json:"name"`
	Default     string `json:"default,omitempty"`
	Required    bool   `json:"required,omitempty"` // no default: it must be given
	Description string `json:"description,omitempty"`
}

// TemplateWindow is one window: its label and its tiled layout.
type TemplateWindow struct {
	Label  string       `json:"label,omitempty"`
	Layout TemplateNode `json:"layout"`
}

// TemplateNode is a pane, or a split of two or more nodes.
type TemplateNode struct {
	// A split: "right" (side by side) or "down" (stacked), the first
	// child's share with two children, and the children.
	Split    string         `json:"split,omitempty"`
	Ratio    float64        `json:"ratio,omitempty"`
	Children []TemplateNode `json:"children,omitempty"`
	// A pane: its program (none: the login shell), directory, extra
	// environment and label.
	Command []string          `json:"command,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Label   string            `json:"label,omitempty"`
	// Shell: Command is a command line run by sh -c, into which
	// arguments go quoted.
	Shell bool `json:"shell,omitempty"`
}

// IsSplit reports whether the node is a split.
func (n TemplateNode) IsSplit() bool { return n.Split != "" }

// Panes appends the node's panes, in order, to out.
func (n TemplateNode) Panes(out []TemplateNode) []TemplateNode {
	if !n.IsSplit() {
		return append(out, n)
	}
	for _, c := range n.Children {
		out = c.Panes(out)
	}
	return out
}

var templateName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// ParseTemplate reads a template from its declaration: a map with name,
// description, label, args, and either layout (a tab) or windows (a
// session).
func ParseTemplate(v any) (Template, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return Template{}, fmt.Errorf("a template is a table, not %s", kindOf(v))
	}
	var t Template
	var err error
	if t.Name, err = str(m, "name"); err != nil {
		return t, err
	}
	if t.Name == "" {
		return t, errors.New(`a template needs a name`)
	}
	if !templateName.MatchString(t.Name) {
		return t, fmt.Errorf("template name %q: use letters, digits, _, . and -", t.Name)
	}
	fail := func(err error) (Template, error) { return t, fmt.Errorf("template %q: %w", t.Name, err) }
	if t.Description, err = str(m, "description"); err != nil {
		return fail(err)
	}
	if t.Label, err = str(m, "label"); err != nil {
		return fail(err)
	}
	if t.Args, err = parseArgs(m["args"]); err != nil {
		return fail(err)
	}
	layout, hasLayout := m["layout"]
	windows, hasWindows := m["windows"]
	switch {
	case hasLayout && hasWindows:
		return fail(errors.New("give layout (a tab) or windows (a session), not both"))
	case hasLayout:
		n, err := parseNode(layout, "layout")
		if err != nil {
			return fail(err)
		}
		t.Windows = []TemplateWindow{{Label: t.Label, Layout: n}}
	case hasWindows:
		t.Session = true
		list, err := arrayOf(windows, "windows")
		if err != nil {
			return fail(err)
		}
		if len(list) == 0 {
			return fail(errors.New("windows is empty"))
		}
		for i, w := range list {
			where := fmt.Sprintf("windows[%d]", i+1)
			wm, _ := w.(map[string]any)
			var tw TemplateWindow
			l, ok := wm["layout"]
			if ok {
				for k := range wm {
					if k != "label" && k != "layout" {
						return fail(fmt.Errorf("%s: a window has label and layout, not %q", where, k))
					}
				}
				if tw.Label, err = str(wm, "label"); err != nil {
					return fail(fmt.Errorf("%s: %w", where, err))
				}
			} else {
				l = w // a window written as its layout alone
			}
			if tw.Layout, err = parseNode(l, where); err != nil {
				return fail(err)
			}
			t.Windows = append(t.Windows, tw)
		}
	default:
		return fail(errors.New("give layout (a tab) or windows (a session)"))
	}
	for k := range m {
		switch k {
		case "name", "description", "label", "args", "layout", "windows":
		default:
			return fail(fmt.Errorf("unknown field %q", k))
		}
	}
	if err := t.checkPlaceholders(); err != nil {
		return fail(err)
	}
	return t, nil
}

func parseArgs(v any) ([]TemplateArg, error) {
	if v == nil {
		return nil, nil
	}
	var out []TemplateArg
	add := func(a TemplateArg) error {
		if !argName.MatchString(a.Name) {
			return fmt.Errorf("argument name %q: use letters, digits and _", a.Name)
		}
		for _, b := range out {
			if b.Name == a.Name {
				return fmt.Errorf("argument %q is given twice", a.Name)
			}
		}
		out = append(out, a)
		return nil
	}
	switch x := v.(type) {
	case []any: // names only: each one required
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("args: a list of names holds %s", kindOf(e))
			}
			if err := add(TemplateArg{Name: s, Required: true}); err != nil {
				return nil, err
			}
		}
	case map[string]any:
		keys := sortedKeys(x)
		for _, k := range keys {
			e := x[k]
			if _, isIndex := strconv.Atoi(k); isIndex == nil {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("args[%s] should be a name, not %s", k, kindOf(e))
				}
				if err := add(TemplateArg{Name: s, Required: true}); err != nil {
					return nil, err
				}
				continue
			}
			a := TemplateArg{Name: k}
			switch d := e.(type) {
			case string:
				a.Default = d
			case json.Number:
				a.Default = d.String()
			case float64:
				a.Default = strconv.FormatFloat(d, 'f', -1, 64)
			case map[string]any:
				var err error
				if a.Description, err = str(d, "description"); err != nil {
					return nil, fmt.Errorf("args.%s: %w", k, err)
				}
				_, has := d["default"]
				if has {
					if a.Default, err = str(d, "default"); err != nil {
						return nil, fmt.Errorf("args.%s: %w", k, err)
					}
				}
				a.Required = !has
			default:
				return nil, fmt.Errorf("args.%s should be its default (a string) or a table, not %s", k, kindOf(e))
			}
			if err := add(a); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("args should be a table, not %s", kindOf(v))
	}
	return out, nil
}

var argName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseNode reads a layout node: a pane (command, cwd, env, label; a
// string alone is a command), or a split (split = "right" or "down",
// ratio, and its children in order).
func parseNode(v any, where string) (TemplateNode, error) {
	var n TemplateNode
	switch x := v.(type) {
	case string:
		n.Command, n.Shell = shellCommand(x), true
		return n, nil
	case []any:
		return n, fmt.Errorf("%s: a split needs split = \"right\" or \"down\"", where)
	case map[string]any:
		split, err := str(x, "split")
		if err != nil {
			return n, fmt.Errorf("%s: %w", where, err)
		}
		if split != "" {
			if split != "right" && split != "down" {
				return n, fmt.Errorf("%s: split is \"right\" or \"down\", not %q", where, split)
			}
			n.Split = split
			if r, ok := x["ratio"]; ok {
				f, ok := number(r)
				if !ok || f <= 0 || f >= 1 {
					return n, fmt.Errorf("%s: ratio is a number between 0 and 1", where)
				}
				n.Ratio = f
			}
			var kids []any
			if c, ok := x["children"]; ok {
				if kids, err = arrayOf(c, where+".children"); err != nil {
					return n, err
				}
			}
			for _, k := range sortedKeys(x) {
				if i, err := strconv.Atoi(k); err == nil && i >= 1 {
					kids = append(kids, x[k])
				} else if k != "split" && k != "ratio" && k != "children" {
					return n, fmt.Errorf("%s: a split has no field %q", where, k)
				}
			}
			if len(kids) < 2 {
				return n, fmt.Errorf("%s: a split needs two or more panes", where)
			}
			if n.Ratio != 0 && len(kids) != 2 {
				return n, fmt.Errorf("%s: ratio is for a split of two; more are shared evenly", where)
			}
			for i, k := range kids {
				c, err := parseNode(k, fmt.Sprintf("%s[%d]", where, i+1))
				if err != nil {
					return n, err
				}
				n.Children = append(n.Children, c)
			}
			return n, nil
		}
		for k, e := range x {
			switch k {
			case "command":
				switch c := e.(type) {
				case string:
					n.Command, n.Shell = shellCommand(c), true
				case []any:
					for _, a := range c {
						s, ok := a.(string)
						if !ok {
							return n, fmt.Errorf("%s.command holds %s", where, kindOf(a))
						}
						n.Command = append(n.Command, s)
					}
				default:
					return n, fmt.Errorf("%s.command is a string or a list, not %s", where, kindOf(e))
				}
			case "cwd", "label":
				s, ok := e.(string)
				if !ok {
					return n, fmt.Errorf("%s.%s is a string, not %s", where, k, kindOf(e))
				}
				if k == "cwd" {
					n.Cwd = s
				} else {
					n.Label = s
				}
			case "env":
				em, ok := e.(map[string]any)
				if !ok {
					return n, fmt.Errorf("%s.env is a table, not %s", where, kindOf(e))
				}
				n.Env = map[string]string{}
				for ek, ev := range em {
					s, ok := ev.(string)
					if !ok {
						return n, fmt.Errorf("%s.env.%s is a string, not %s", where, ek, kindOf(ev))
					}
					n.Env[ek] = s
				}
			default:
				return n, fmt.Errorf("%s: a pane has no field %q", where, k)
			}
		}
		return n, nil
	}
	return n, fmt.Errorf("%s is a pane or a split, not %s", where, kindOf(v))
}

// shellCommand runs a command line through sh, so that it may use the
// shell's syntax.
func shellCommand(s string) []string { return []string{"/bin/sh", "-c", s} }

// ---- arguments --------------------------------------------------------------

var placeholder = regexp.MustCompile(`\{\{|\}\}|\{([^{}]*)\}`)

// fill replaces {name} with args[name] and {{ }} with braces; with quote,
// each value is quoted for sh, so it stays one word whatever it holds.
func fill(s string, args map[string]string, quote bool) (string, error) {
	var bad error
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		switch m {
		case "{{":
			return "{"
		case "}}":
			return "}"
		}
		name := m[1 : len(m)-1]
		v, ok := args[name]
		if !ok && bad == nil {
			bad = fmt.Errorf("{%s} is not one of the template's arguments", name)
		}
		if quote {
			return shellQuote(v)
		}
		return v
	})
	return out, bad
}

// eachText calls f on each text field that may hold arguments; shell is
// set for a command line sh runs.
func (t *Template) eachText(f func(s *string, shell bool) error) error {
	if err := f(&t.Label, false); err != nil {
		return err
	}
	for i := range t.Windows {
		w := &t.Windows[i]
		if err := f(&w.Label, false); err != nil {
			return err
		}
		if err := w.Layout.eachText(f); err != nil {
			return err
		}
	}
	return nil
}

func (n *TemplateNode) eachText(f func(s *string, shell bool) error) error {
	for i := range n.Children {
		if err := n.Children[i].eachText(f); err != nil {
			return err
		}
	}
	for i := range n.Command {
		if err := f(&n.Command[i], n.Shell && i == len(n.Command)-1); err != nil {
			return err
		}
	}
	if err := f(&n.Cwd, false); err != nil {
		return err
	}
	if err := f(&n.Label, false); err != nil {
		return err
	}
	for k, v := range n.Env {
		if err := f(&v, false); err != nil {
			return err
		}
		n.Env[k] = v
	}
	return nil
}

// checkPlaceholders makes sure every {name} is a declared argument.
func (t Template) checkPlaceholders() error {
	args := map[string]string{}
	for _, a := range t.Args {
		args[a.Name] = ""
	}
	c := t.clone()
	return c.eachText(func(s *string, shell bool) error { _, err := fill(*s, args, shell); return err })
}

func (t Template) clone() Template {
	b, _ := json.Marshal(t)
	var c Template
	_ = json.Unmarshal(b, &c)
	return c
}

// Missing are the required arguments that given lacks.
func (t Template) Missing(given map[string]string) []TemplateArg {
	var out []TemplateArg
	for _, a := range t.Args {
		if _, ok := given[a.Name]; !ok && a.Required {
			out = append(out, a)
		}
	}
	return out
}

// Expand fills the template's fields from given, the defaults filling in
// the rest. A required argument that is missing, or one the template does
// not take, is an error.
func (t Template) Expand(given map[string]string) (Template, error) {
	args := map[string]string{}
	known := map[string]bool{}
	for _, a := range t.Args {
		known[a.Name] = true
		if v, ok := given[a.Name]; ok {
			args[a.Name] = v
		} else if a.Required {
			return t, fmt.Errorf("template %q needs the argument %s", t.Name, a.Name)
		} else {
			args[a.Name] = a.Default
		}
	}
	for k := range given {
		if !known[k] {
			return t, fmt.Errorf("template %q takes no argument %s", t.Name, k)
		}
	}
	c := t.clone()
	err := c.eachText(func(s *string, shell bool) error {
		v, err := fill(*s, args, shell)
		*s = v
		return err
	})
	return c, err
}

// ---- layouts ---------------------------------------------------------------

// Layout is the node as session.create and session.new_window take it.
func (n TemplateNode) Layout() map[string]any {
	if !n.IsSplit() {
		opts := map[string]any{}
		if len(n.Command) > 0 {
			opts["command"] = n.Command
		}
		if n.Cwd != "" {
			opts["cwd"] = n.Cwd
		}
		if len(n.Env) > 0 {
			opts["env"] = n.Env
		}
		b := map[string]any{"flavor": ShellFlavor, "options": opts}
		if n.Label != "" {
			b["label"] = n.Label
		}
		return map[string]any{"block": b}
	}
	return splitLayout(n.Split, n.Ratio, n.Children, func(c TemplateNode) map[string]any { return c.Layout() })
}

// splitLayout writes a split of kids: two share by ratio (0: evenly), more
// are shared evenly by nesting.
func splitLayout[T any](split string, ratio float64, kids []T, leaf func(T) map[string]any) map[string]any {
	if len(kids) == 1 {
		return leaf(kids[0])
	}
	dir := "horizontal"
	if split == "down" {
		dir = "vertical"
	}
	if len(kids) > 2 || ratio == 0 {
		ratio = 1 / float64(len(kids))
	}
	return map[string]any{"split": map[string]any{
		"direction": dir, "ratio": ratio,
		"before": leaf(kids[0]),
		"after":  splitLayout(split, 0, kids[1:], leaf),
	}}
}

// Caller makes server calls.
type Caller interface {
	Call(ctx context.Context, method string, payload, out any) error
}

// CreateSession makes a session from an expanded template: a tab template
// gives a session of one window. The session takes the template's label
// (a tab template's names its tab too) unless label is set.
func CreateSession(ctx context.Context, c Caller, t Template, label string) (string, error) {
	if label == "" {
		label = t.Label
	}
	var wins []any
	for _, w := range t.Windows {
		win := map[string]any{"layout": w.Layout.Layout()}
		if w.Label != "" {
			win["window_label"] = w.Label
		}
		wins = append(wins, win)
	}
	p := map[string]any{"initial_windows": wins}
	if label != "" {
		p["label"] = label
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	if err := c.Call(ctx, "session.create", p, &out); err != nil {
		return "", err
	}
	return out.SessionID, nil
}

// NewTabs opens the expanded template's windows in session sid, the first
// of them focused, and returns their IDs.
func NewTabs(ctx context.Context, c Caller, sid string, t Template) ([]string, error) {
	var ids []string
	for i, w := range t.Windows {
		p := map[string]any{"session_id": sid, "layout": w.Layout.Layout(), "focus": i == 0}
		if w.Label != "" {
			p["window_label"] = w.Label
		}
		var out struct {
			WindowID string `json:"window_id"`
		}
		if err := c.Call(ctx, "session.new_window", p, &out); err != nil {
			return ids, err
		}
		ids = append(ids, out.WindowID)
	}
	return ids, nil
}

// MergeTemplates puts client templates over server ones of the same name
// (TUI-TPL-001), sorted by name.
func MergeTemplates(client, server []Template) []Template {
	by := map[string]Template{}
	for _, t := range server {
		t.Source = "server"
		by[t.Name] = t
	}
	for _, t := range client {
		t.Source = "client"
		by[t.Name] = t
	}
	out := make([]Template, 0, len(by))
	for _, t := range by {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FindTemplate returns the template called name.
func FindTemplate(ts []Template, name string) (Template, bool) {
	for _, t := range ts {
		if t.Name == name {
			return t, true
		}
	}
	return Template{}, false
}

// ---- helpers ----------------------------------------------------------------

func str(m map[string]any, k string) (string, error) {
	v, ok := m[k]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s is a string, not %s", k, kindOf(v))
	}
	return s, nil
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case int:
		return float64(x), true
	}
	return 0, false
}

// arrayOf reads a list, written as a list or as a table keyed 1..n.
func arrayOf(v any, where string) ([]any, error) {
	switch x := v.(type) {
	case []any:
		return x, nil
	case map[string]any:
		if len(x) == 0 {
			return nil, nil
		}
		out := make([]any, len(x))
		for k, e := range x {
			i, err := strconv.Atoi(k)
			if err != nil || i < 1 || i > len(x) {
				return nil, fmt.Errorf("%s is a list, but has the field %q", where, k)
			}
			out[i-1] = e
		}
		return out, nil
	}
	return nil, fmt.Errorf("%s is a list, not %s", where, kindOf(v))
}

// sortedKeys orders keys numerically where they are numbers, then by name.
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, ea := strconv.Atoi(keys[i])
		b, eb := strconv.Atoi(keys[j])
		switch {
		case ea == nil && eb == nil:
			return a < b
		case ea == nil:
			return true
		case eb == nil:
			return false
		}
		return keys[i] < keys[j]
	})
	return keys
}

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "nil"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case float64, json.Number, int:
		return "a number"
	case []any, map[string]any:
		return "a table"
	}
	return strings.TrimPrefix(fmt.Sprintf("%T", v), "*")
}

// ---- applying ----------------------------------------------------------------

// ApplyLayoutMethod is nemo's method that lays a window out anew in one
// step (TUI-TPL-003).
const ApplyLayoutMethod = "nemo.window.apply_layout"

// Pane is a pane as a template is applied to it: its block and label.
type Pane struct {
	BlockID string
	Label   string
}

// MatchPanes pairs a window's panes with a template window's, by label
// first, then in order (TUI-TPL-003). match[i] is the block for the
// template's i-th pane, "" for one to create; extra are the panes left
// over, in order.
func MatchPanes(tw TemplateWindow, panes []Pane) (match []string, extra []string) {
	want := tw.Layout.Panes(nil)
	match = make([]string, len(want))
	taken := make([]bool, len(panes))
	for i, p := range want {
		if p.Label == "" {
			continue
		}
		for j, q := range panes {
			if !taken[j] && q.Label == p.Label {
				match[i], taken[j] = q.BlockID, true
				break
			}
		}
	}
	j := 0
	for i := range want {
		if match[i] != "" {
			continue
		}
		for j < len(panes) && taken[j] {
			j++
		}
		if j < len(panes) {
			match[i], taken[j] = panes[j].BlockID, true
		}
	}
	for j, q := range panes {
		if !taken[j] {
			extra = append(extra, q.BlockID)
		}
	}
	return match, extra
}

// ApplyLayout writes the layout nemo.window.apply_layout takes to lay a
// window out as tw says: matched panes by block ID, new ones as blocks,
// and, unless closeExtra, the panes left over stacked in a split at the
// right, sharing it by count.
func ApplyLayout(tw TemplateWindow, panes []Pane, closeExtra bool) map[string]any {
	match, extra := MatchPanes(tw, panes)
	i := 0
	var write func(n TemplateNode) map[string]any
	write = func(n TemplateNode) map[string]any {
		if !n.IsSplit() {
			id := match[i]
			i++
			if id != "" {
				return map[string]any{"block_id": id}
			}
			return n.Layout()
		}
		return splitLayout(n.Split, n.Ratio, n.Children, write)
	}
	root := write(tw.Layout)
	if closeExtra || len(extra) == 0 {
		return root
	}
	kept := splitLayout("down", 0, extra, func(id string) map[string]any { return map[string]any{"block_id": id} })
	n := len(match)
	return map[string]any{"split": map[string]any{
		"direction": "horizontal", "ratio": float64(n) / float64(n+len(extra)),
		"before": root, "after": kept,
	}}
}

// ApplyToWindow lays window wid of session sid out as the expanded
// template window tw says, its panes being panes in layout order.
func ApplyToWindow(ctx context.Context, c Caller, sid, wid string, tw TemplateWindow, panes []Pane, closeExtra bool) error {
	p := map[string]any{"session_id": sid, "window_id": wid, "layout": ApplyLayout(tw, panes, closeExtra)}
	if _, extra := MatchPanes(tw, panes); closeExtra && len(extra) > 0 {
		// Only the panes seen: one added since is refused, not closed.
		p["close_blocks"] = extra
	}
	if err := c.Call(ctx, ApplyLayoutMethod, p, nil); err != nil {
		return err
	}
	if tw.Label != "" {
		return c.Call(ctx, "session.set_window_label", map[string]any{"session_id": sid, "window_id": wid, "label": tw.Label}, nil)
	}
	return nil
}

// WindowPanes are a view window's tiled panes in layout order, with
// their labels.
func WindowPanes(w ViewWindow) []Pane {
	labels := map[string]string{}
	for _, l := range w.Layers {
		for _, b := range l.Blocks {
			labels[b.BlockID] = b.Label
		}
	}
	var out []Pane
	for _, id := range w.Tiled().Leaves(nil) {
		out = append(out, Pane{BlockID: id, Label: labels[id]})
	}
	return out
}

// ApplyToSession lays session v out as the expanded template t says: each
// template window goes to the window of the same label, then to the rest
// in order, and template windows left over open as new tabs. Windows the
// template does not reach stay as they are.
func ApplyToSession(ctx context.Context, c Caller, v View, t Template, closeExtra bool) error {
	taken := make([]bool, len(v.Windows))
	target := make([]int, len(t.Windows))
	for i := range target {
		target[i] = -1
	}
	for i, tw := range t.Windows {
		if tw.Label == "" {
			continue
		}
		for j, w := range v.Windows {
			if !taken[j] && w.Label == tw.Label {
				target[i], taken[j] = j, true
				break
			}
		}
	}
	j := 0
	for i := range t.Windows {
		if target[i] >= 0 {
			continue
		}
		for j < len(v.Windows) && taken[j] {
			j++
		}
		if j < len(v.Windows) {
			target[i], taken[j] = j, true
		}
	}
	var rest Template
	done := 0
	for i, tw := range t.Windows {
		if target[i] < 0 {
			rest.Windows = append(rest.Windows, tw)
			continue
		}
		w := v.Windows[target[i]]
		if err := ApplyToWindow(ctx, c, v.SessionID, w.WindowID, tw, WindowPanes(w), closeExtra); err != nil {
			if done > 0 {
				return fmt.Errorf("%w (%d of the tabs before it were laid out)", err, done)
			}
			return err
		}
		done++
	}
	if len(rest.Windows) > 0 {
		_, err := NewTabs(ctx, c, v.SessionID, rest)
		return err
	}
	return nil
}
