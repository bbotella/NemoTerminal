// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Fake is an in-memory Ghostty for tests. It runs the scripts this package
// generates against a model of windows, tabs and terminals, and never
// starts osascript. CloseTerminal and CloseWindow act as the user would.
type Fake struct {
	mu      sync.Mutex
	scripts []string
	n       map[string]int // per-kind ID counters
	windows []*fakeWindow
}

type fakeWindow struct {
	id   string
	tabs []*fakeTab
}

type fakeTab struct {
	id    string
	terms []string
}

var (
	reFakeNewTab = regexp.MustCompile(`new tab in window id "([^"]*)"`)
	reFakeSplit  = regexp.MustCompile(`split terminal id "([^"]*)" direction (\w+)`)
	reFakeTabRef = regexp.MustCompile(`(select|close) tab \(tab id "([^"]*)" of window id "([^"]*)"\)`)
	reFakeFocus  = regexp.MustCompile(`focus terminal id "([^"]*)"`)
)

func (f *Fake) next(kind string) string {
	if f.n == nil {
		f.n = map[string]int{}
	}
	f.n[kind]++
	return fmt.Sprintf("%s%d", kind, f.n[kind])
}

func (f *Fake) window(id string) *fakeWindow {
	for _, w := range f.windows {
		if w.id == id {
			return w
		}
	}
	return nil
}

// find returns the window and tab holding a terminal.
func (f *Fake) find(term string) (*fakeWindow, *fakeTab) {
	for _, w := range f.windows {
		for _, t := range w.tabs {
			for _, s := range t.terms {
				if s == term {
					return w, t
				}
			}
		}
	}
	return nil, nil
}

// Run implements Scripter.
func (f *Fake) Run(_ context.Context, s string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, s)
	switch {
	case strings.Contains(s, "return version"):
		return "1.4.0", nil
	case strings.Contains(s, "repeat with w in windows"):
		var b strings.Builder
		for _, w := range f.windows {
			for _, t := range w.tabs {
				for _, term := range t.terms {
					fmt.Fprintf(&b, "%s\t%s\t%s\n", w.id, t.id, term)
				}
			}
		}
		return strings.TrimSpace(b.String()), nil
	case strings.Contains(s, "new window"):
		w := &fakeWindow{id: f.next("W")}
		t := &fakeTab{id: f.next("T"), terms: []string{f.next("S")}}
		w.tabs = []*fakeTab{t}
		f.windows = append(f.windows, w)
		return w.id + "\t" + t.id + "\t" + t.terms[0], nil
	}
	if m := reFakeNewTab.FindStringSubmatch(s); m != nil {
		w := f.window(m[1])
		if w == nil {
			return "", fmt.Errorf("no window %s", m[1])
		}
		t := &fakeTab{id: f.next("T"), terms: []string{f.next("S")}}
		w.tabs = append(w.tabs, t)
		return t.id + "\t" + t.terms[0], nil
	}
	if m := reFakeSplit.FindStringSubmatch(s); m != nil {
		_, t := f.find(m[1])
		if t == nil {
			return "", fmt.Errorf("no terminal %s", m[1])
		}
		id := f.next("S")
		t.terms = append(t.terms, id)
		return id, nil
	}
	if m := reFakeTabRef.FindStringSubmatch(s); m != nil {
		w := f.window(m[3])
		if w == nil {
			return "", fmt.Errorf("no window %s", m[3])
		}
		for i, t := range w.tabs {
			if t.id == m[2] {
				if m[1] == "close" {
					w.tabs = append(w.tabs[:i], w.tabs[i+1:]...)
					f.dropEmpty()
				}
				return "", nil
			}
		}
		return "", fmt.Errorf("no tab %s", m[2])
	}
	if m := reFakeFocus.FindStringSubmatch(s); m != nil {
		if w, _ := f.find(m[1]); w == nil {
			return "", fmt.Errorf("no terminal %s", m[1])
		}
		return "", nil
	}
	return "", fmt.Errorf("fake Ghostty does not understand %q", s)
}

// dropEmpty removes tabs without terminals and windows without tabs, as
// Ghostty does.
func (f *Fake) dropEmpty() {
	var ws []*fakeWindow
	for _, w := range f.windows {
		var ts []*fakeTab
		for _, t := range w.tabs {
			if len(t.terms) > 0 {
				ts = append(ts, t)
			}
		}
		if w.tabs = ts; len(ts) > 0 {
			ws = append(ws, w)
		}
	}
	f.windows = ws
}

// CloseTerminal closes a terminal as the user would.
func (f *Fake) CloseTerminal(term string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, t := f.find(term); t != nil {
		for i, s := range t.terms {
			if s == term {
				t.terms = append(t.terms[:i], t.terms[i+1:]...)
				break
			}
		}
		f.dropEmpty()
	}
}

// CloseWindow closes a window as the user would.
func (f *Fake) CloseWindow(win string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, w := range f.windows {
		if w.id == win {
			f.windows = append(f.windows[:i], f.windows[i+1:]...)
			return
		}
	}
}

// Scripts returns the scripts run so far.
func (f *Fake) Scripts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.scripts...)
}

// Commands summarises the scripts run so far, one line each:
// "window", "tab W1", "split S1 right", "select T2", "close T1", "list",
// "version" or "focus S1".
func (f *Fake) Commands() []string {
	var out []string
	for _, s := range f.Scripts() {
		switch {
		case strings.Contains(s, "return version"):
			out = append(out, "version")
		case strings.Contains(s, "repeat with w in windows"):
			out = append(out, "list")
		case strings.Contains(s, "new window"):
			out = append(out, "window")
		default:
			if m := reFakeNewTab.FindStringSubmatch(s); m != nil {
				out = append(out, "tab "+m[1])
			} else if m := reFakeSplit.FindStringSubmatch(s); m != nil {
				out = append(out, "split "+m[1]+" "+m[2])
			} else if m := reFakeTabRef.FindStringSubmatch(s); m != nil {
				out = append(out, m[1]+" "+m[2])
			} else if m := reFakeFocus.FindStringSubmatch(s); m != nil {
				out = append(out, "focus "+m[1])
			} else {
				out = append(out, "?")
			}
		}
	}
	return out
}
