// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bbotella/NemoTerminal/internal/tui/finder"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// TemplateListMethod is nemo's method listing the server's templates.
const TemplateListMethod = "nemo.template.list"

// DefaultTemplate is the template new tabs and sessions get, when there is
// one (TUI-TPL-002).
const DefaultTemplate = "default"

// templateArgs are the arguments of the template actions.
type templateArgs struct {
	Template string            `json:"template"`
	Args     map[string]string `json:"args"`
	Label    string            `json:"label"`
	// orShell: with no template of that name, a plain shell (ui.new_tab
	// and ui.new_session asking for the default).
	OrShell bool `json:"or_shell"`
	// CloseExtra: ui.apply_template closes the panes the template leaves
	// out instead of keeping them.
	CloseExtra bool `json:"close_extra"`
}

// ServerTemplates asks the server for its templates; a Rex server, which
// has none, gives an empty list.
func ServerTemplates(ctx context.Context, c clientcore.Caller) ([]clientcore.Template, error) {
	var out struct {
		Templates []clientcore.Template `json:"templates"`
	}
	err := c.Call(ctx, TemplateListMethod, nil, &out)
	var pe *proto.Error
	if errors.As(err, &pe) && (pe.Code == "method_not_found" || pe.Code == "not_supported") {
		return nil, nil
	}
	return out.Templates, err
}

// templateAction runs ui.new_tab_from or ui.new_session_from: it picks the
// template (by name, else in the finder), asks for the arguments it needs,
// then opens it.
func (u *UI) templateAction(name string, raw json.RawMessage) {
	var a templateArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			u.say(u.text("message.bad_argument", "name", name, "error", err.Error()))
			return
		}
	}
	c := u.st.Conn
	if c == nil {
		return
	}
	mine := u.cfg.Templates
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		theirs, err := ServerTemplates(ctx, c)
		if err != nil {
			u.post(noticeMsg(u.text("message.template_error", "error", err.Error())))
			return
		}
		all := clientcore.MergeTemplates(mine, theirs)
		u.post(func() {
			if a.Template != "" {
				t, ok := clientcore.FindTemplate(all, a.Template)
				switch {
				case ok:
					u.askTemplateArgs(name, t, a)
				case a.OrShell:
					u.openShell(name)
				default:
					u.say(u.text("message.no_template", "template", a.Template))
				}
				return
			}
			u.findTemplate(all, func(t clientcore.Template) { u.askTemplateArgs(name, t, a) })
		})
	}()
}

// findTemplate shows the templates in the finder, marked by where they
// were declared (TUI-TPL-001).
func (u *UI) findTemplate(all []clientcore.Template, done func(clientcore.Template)) {
	items := make([]finder.Item, 0, len(all))
	for _, t := range all {
		items = append(items, finder.Item{Title: t.Name, Detail: t.Description,
			Hint: u.text("finder.template_source", "source", t.Source), Value: t})
	}
	u.showFinder(finder.New(u.text("finder.templates"), items, nil), func(it finder.Item) {
		done(it.Value.(clientcore.Template))
	})
}

// askTemplateArgs asks, one prompt each, for the required arguments that
// a lacks, then opens the template.
func (u *UI) askTemplateArgs(action string, t clientcore.Template, a templateArgs) {
	if a.Args == nil {
		a.Args = map[string]string{}
	}
	missing := t.Missing(a.Args)
	if len(missing) == 0 {
		u.openTemplate(action, t, a)
		return
	}
	arg := missing[0]
	title := u.text("prompt.template_argument", "template", t.Name, "name", arg.Name)
	u.askText(title, "", func(v string) {
		a.Args[arg.Name] = v
		u.askTemplateArgs(action, t, a)
	})
}

// openTemplate expands the template and opens it: as tabs of the session
// shown, or as a new session, which the UI then shows.
func (u *UI) openTemplate(action string, t clientcore.Template, a templateArgs) {
	e, err := t.Expand(a.Args)
	if err != nil {
		u.say(u.text("message.template_error", "error", err.Error()))
		return
	}
	c, sid, view := u.st.Conn, u.o.SessionID, u.st.View
	if c == nil {
		return
	}
	var win clientcore.ViewWindow
	if view != nil {
		win, _ = view.Window(view.ActiveWindowID)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		var err error
		switch action {
		case "ui.apply_template":
			switch {
			case view == nil:
				err = errors.New("no session is shown")
			case e.Session:
				err = clientcore.ApplyToSession(ctx, c, *view, e, a.CloseExtra)
			case win.WindowID == "":
				err = errors.New("the session has no window")
			default:
				err = clientcore.ApplyToWindow(ctx, c, sid, win.WindowID, e.Windows[0], clientcore.WindowPanes(win), a.CloseExtra)
			}
			var pe *proto.Error
			if errors.As(err, &pe) && pe.Code == "method_not_found" {
				err = errors.New("this server cannot apply a template (it is not a nemo server)")
			}
		case "ui.new_session_from":
			var nsid string
			if nsid, err = clientcore.CreateSession(ctx, c, e, a.Label); err == nil {
				u.post(func() { u.switchSession(nsid) })
			}
		default:
			_, err = clientcore.NewTabs(ctx, c, sid, e)
		}
		if err != nil {
			u.post(noticeMsg(u.text("message.template_error", "error", err.Error())))
		}
	}()
}

// openShell opens a plain shell: a tab, or a session of one.
func (u *UI) openShell(action string) {
	t := clientcore.Template{Name: "shell", Windows: []clientcore.TemplateWindow{{}}}
	u.openTemplate(action, t, templateArgs{})
}

// openDefault is ui.new_tab and ui.new_session: the default template when
// there is one (its first tab only, for a tab), else a shell. A default
// that needs arguments goes to the template action, which asks for them.
func openDefault(ctx context.Context, e Env, session bool) error {
	theirs, err := ServerTemplates(ctx, e)
	if err != nil {
		return err
	}
	from := "ui.new_tab_from"
	if session {
		from = "ui.new_session_from"
	}
	t, ok := clientcore.FindTemplate(clientcore.MergeTemplates(e.Templates(), theirs), DefaultTemplate)
	if !ok {
		t = clientcore.Template{Name: "shell", Windows: []clientcore.TemplateWindow{{}}}
	} else if len(t.Missing(nil)) > 0 {
		return e.Local(from, json.RawMessage(`{"template":"`+DefaultTemplate+`"}`))
	}
	x, err := t.Expand(nil)
	if err != nil {
		return err
	}
	if session {
		sid, err := clientcore.CreateSession(ctx, e, x, "")
		if err != nil {
			return err
		}
		b, _ := json.Marshal(map[string]string{"session": sid})
		return e.Local("ui.switch_session", b)
	}
	x.Windows = x.Windows[:1] // a new tab is one tab, whatever the default lays out
	_, err = clientcore.NewTabs(ctx, e, e.SessionID(), x)
	return err
}
