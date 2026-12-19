// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"fmt"

	lua "github.com/yuin/gopher-lua"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// TemplateListMethod is nemo's own method that lists the server's
// templates (TUI-TPL-001); Rex servers do not have it.
const TemplateListMethod = "nemo.template.list"

// templateTable is rex.template: called with a table in the configuration
// file it declares a template; its functions list the server's templates
// and open them, wherever API calls can be made (actions, scripts,
// nemo do -e).
func (r *runtime) templateTable() *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("list", L.NewFunction(r.templateList))
	t.RawSetString("new_session", L.NewFunction(r.templateNewSession))
	t.RawSetString("new_tab", L.NewFunction(r.templateNewTab))
	mt := L.NewTable()
	mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
		L.Remove(1) // the table itself
		return r.templateDeclare(L)
	}))
	L.SetMetatable(t, mt)
	return t
}

// templateDeclare is rex.template{name=, description=, args=, label=,
// layout= | windows=}.
func (r *runtime) templateDeclare(L *lua.LState) int {
	if r.kind != kindConfig {
		L.RaiseError("rex.template: templates are declared in the configuration file")
	}
	if !r.loadOnly("rex.template") {
		return 0
	}
	v, err := ToGo(L.Get(1))
	if err != nil {
		r.diag("error", "rex.template: "+err.Error())
		return 0
	}
	tpl, err := clientcore.ParseTemplate(v)
	if err != nil {
		r.diag("error", "rex.template: "+err.Error()+", so it is left out")
		return 0
	}
	tpl.Name = r.cfg.ownName(tpl.Name)
	for i, old := range r.cfg.Templates {
		if old.Name == tpl.Name {
			r.diag("warning", fmt.Sprintf("rex.template: %q is declared again; the later one is used", tpl.Name))
			r.cfg.Templates = append(r.cfg.Templates[:i], r.cfg.Templates[i+1:]...)
			break
		}
	}
	r.cfg.Templates = append(r.cfg.Templates, tpl)
	return 0
}

// templateCaller adapts the runtime's caller to clientcore.Caller.
type templateCaller struct {
	r *runtime
	c Caller
}

func (tc templateCaller) Call(_ context.Context, method string, payload, out any) error {
	raw, err := tc.r.callRaw(tc.c, method, payload)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// serverTemplates asks the server for its templates.
func (r *runtime) serverTemplates(c Caller) ([]clientcore.Template, error) {
	var out struct {
		Templates []clientcore.Template `json:"templates"`
	}
	if err := (templateCaller{r, c}).Call(r.context(), TemplateListMethod, nil, &out); err != nil {
		return nil, err
	}
	return out.Templates, nil
}

// templateList is rex.template.list(): the server's templates.
func (r *runtime) templateList(L *lua.LState) int {
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.template.list", TemplateListMethod)
	}
	ts, err := r.serverTemplates(c)
	if err != nil {
		return pushResult(L, nil, err)
	}
	b, _ := json.Marshal(ts)
	return pushResult(L, JSONToLua(L, b), nil)
}

// expandNamed finds template name on the server and fills it from args,
// a table of strings.
func (r *runtime) expandNamed(L *lua.LState, c Caller, name string, args lua.LValue) (clientcore.Template, error) {
	ts, err := r.serverTemplates(c)
	if err != nil {
		return clientcore.Template{}, err
	}
	t, ok := clientcore.FindTemplate(ts, name)
	if !ok {
		return t, fmt.Errorf("the server has no template %q", name)
	}
	given := map[string]string{}
	if at, ok := args.(*lua.LTable); ok {
		var bad error
		at.ForEach(func(k, v lua.LValue) {
			if _, isStr := k.(lua.LString); !isStr && bad == nil {
				bad = fmt.Errorf("template arguments are named, not %s", typeName(k))
			}
			given[lua.LVAsString(k)] = lua.LVAsString(v)
		})
		if bad != nil {
			return t, bad
		}
	} else if args != lua.LNil {
		return t, fmt.Errorf("template arguments are a table, not %s", typeName(args))
	}
	return t.Expand(given)
}

// templateNewSession is rex.template.new_session(name, args, label): it
// makes a session from a server template and returns its ID.
func (r *runtime) templateNewSession(L *lua.LState) int {
	name := L.CheckString(1)
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.template.new_session", "session.create")
	}
	t, err := r.expandNamed(L, c, name, L.Get(2))
	if err != nil {
		return pushResult(L, nil, err)
	}
	sid, err := clientcore.CreateSession(r.context(), templateCaller{r, c}, t, L.OptString(3, ""))
	if err != nil {
		return pushResult(L, nil, err)
	}
	return pushResult(L, lua.LString(sid), nil)
}

// templateNewTab is rex.template.new_tab(name, args, session): it opens a
// server template's windows in a session (by default the current one) and
// returns their IDs.
func (r *runtime) templateNewTab(L *lua.LState) int {
	name := L.CheckString(1)
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.template.new_tab", "session.new_window")
	}
	sid := L.OptString(3, r.sessionID())
	if sid == "" {
		return pushResult(L, nil, fmt.Errorf("rex.template.new_tab: no session to open it in"))
	}
	t, err := r.expandNamed(L, c, name, L.Get(2))
	if err != nil {
		return pushResult(L, nil, err)
	}
	ids, err := clientcore.NewTabs(r.context(), templateCaller{r, c}, sid, t)
	if err != nil {
		return pushResult(L, nil, err)
	}
	out := L.NewTable()
	for _, id := range ids {
		out.Append(lua.LString(id))
	}
	return pushResult(L, out, nil)
}
