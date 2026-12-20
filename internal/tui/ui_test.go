// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"

	"github.com/bbotella/NemoTerminal/internal/tui/pane"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// The harness: the UI runs against an in-process server, reading keys
// from a pipe and drawing into a VT engine that stands in for the outer
// terminal, which the test reads back.

type harness struct {
	t      *testing.T
	ep     clientcore.Endpoint
	c      *clientcore.Conn // the test's own client
	sid    string
	keys   *io.PipeWriter
	screen vt.Terminal
	stop   chan struct{}
	resize chan [2]int
	done   chan error
	keymap chan struct{}
}

func startUI(t *testing.T, argv ...string) *harness {
	t.Helper()
	return startUIWith(t, Options{}, argv...)
}

// startUIWith starts the UI with the unexported options of o.
func startUIWith(t *testing.T, o Options, argv ...string) *harness {
	t.Helper()
	h := &harness{t: t, ep: testServerWith(t, o.initLua), resize: make(chan [2]int, 1)}
	h.c = testDial(t, h.ep, "test")
	layout := map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": argv}}}
	var cr struct {
		SessionID string `json:"session_id"`
	}
	h.call("session.create", map[string]any{"label": "work", "initial_windows": []any{map[string]any{"layout": layout}}}, &cr)
	h.sid = cr.SessionID
	h.call("session.attach", map[string]any{"session_id": h.sid}, nil)

	h.open(o)
	return h
}

// open runs a UI on the harness's session, with a new outer terminal and
// keys, and waits for its keymap. The harness ends it on cleanup.
func (h *harness) open(o Options) {
	t := h.t
	t.Helper()
	h.stop, h.done, h.keymap = make(chan struct{}), make(chan error, 1), make(chan struct{}, 4)
	h.screen = vt.New(vt.Options{Cols: 110, Rows: 30, Engine: "cvt"})
	screen := h.screen
	t.Cleanup(func() { screen.Close() })
	pr, pw := io.Pipe()
	h.keys = pw
	uc := testDial(t, h.ep, "nemo-ui")
	stop, done, keymap := h.stop, h.done, h.keymap
	go func() {
		done <- Run(context.Background(), Options{Conn: uc, SessionID: h.sid, In: pr, Out: screen,
			Width: 110, Height: 30, Resize: h.resize, Stop: stop, Env: []string{"TERM=xterm-256color"},
			Profile: colorprofile.TrueColor, Timeout: 5 * time.Second, Sidebar: true, keymapLoaded: keymap,
			pasteDelay: o.pasteDelay, pasteGiveUp: o.pasteGiveUp, ConfigPath: o.ConfigPath, paneProtocol: o.paneProtocol,
			StatePath: o.StatePath, State: o.State})
	}()
	t.Cleanup(func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		pw.Close()
		select {
		case err := <-done:
			done <- err
		case <-time.After(5 * time.Second):
			t.Error("the UI did not end")
		}
	})
	select {
	case <-keymap:
	case <-time.After(10 * time.Second):
		t.Fatal("the UI never loaded its keymap")
	}
}

// close detaches the UI as SIGHUP would and waits for it to end.
func (h *harness) close() {
	h.t.Helper()
	close(h.stop)
	select {
	case err := <-h.done:
		if err != nil {
			h.t.Errorf("the UI ended with %v", err)
		}
		h.done <- err
	case <-time.After(5 * time.Second):
		h.t.Fatal("the UI did not end")
	}
}

func (h *harness) call(method string, payload, out any) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.c.Call(ctx, method, payload, out); err != nil {
		h.t.Fatalf("%s: %v", method, err)
	}
}

func (h *harness) send(s string) {
	h.t.Helper()
	if _, err := io.WriteString(h.keys, s); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) text() string {
	var lines []string
	vt.ViewOf(h.screen).View(true, func(_ int, row []vt.Cell) {
		var b strings.Builder
		for _, c := range row {
			if c.Width > 0 {
				b.WriteString(c.Content)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	})
	return strings.Join(lines, "\n")
}

func (h *harness) waitFor(what string, ok func(string) bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok(h.text()) {
		if time.Now().After(deadline) {
			h.t.Fatalf("waiting for %s; the screen:\n%s", what, h.text())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *harness) waitText(s string) {
	h.t.Helper()
	h.waitFor(strings.TrimSpace(s), func(t string) bool { return strings.Contains(t, s) })
}

func (h *harness) view() clientcore.View {
	var raw clientcore.View
	h.call("session.view", map[string]any{"session_id": h.sid}, &raw)
	return raw
}

// kitty is a key as the kitty keyboard protocol reports it: ctrl+shift
// and the key's codepoint.
func kitty(r rune) string { return "\x1b[" + itoa(int(r)) + ";6u" }

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// covers: TUI-OPEN-001 TUI-RENDER-001 TUI-KEY-001 TUI-LAYOUT-001 TUI-LAYOUT-004 TUI-LAYOUT-005
func TestUIShowsAndTypes(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", `printf 'hello\r\n'; exec cat`)
	h.waitText("hello")
	h.waitText(" work ") // the status bar and the sidebar
	h.send("typed\r")
	h.waitFor("the echo", func(s string) bool { return strings.Count(s, "typed") >= 2 })
	// A paste reaches the pane whole.
	h.send("\x1b[200~pasted\x1b[201~\r")
	h.waitFor("the pasted text", func(s string) bool { return strings.Count(s, "pasted") >= 2 })
}

// covers: TUI-KEY-002 TUI-KEY-003 TUI-LAYOUT-002
func TestUIKeys(t *testing.T) {
	h := startUI(t, "/bin/cat")
	// ctrl+shift+d splits; the new pane shows beside the first.
	h.send(kitty('d'))
	h.waitFor("the split", func(string) bool {
		v := h.view()
		w, _ := v.Window(v.ActiveWindowID)
		return len(w.Tiled().Leaves(nil)) == 2
	})
	h.waitText("│")
	// ctrl+shift+t opens a tab; ctrl+shift+r asks for its name.
	h.send(kitty('t'))
	h.waitFor("the new tab", func(s string) bool {
		return len(h.view().Windows) == 2 && strings.Count(strings.SplitN(s, "\n", 2)[0], "Window") == 2
	})
	h.send(kitty('r'))
	h.waitText("Rename tab")
	h.send("logs\r")
	h.waitText(" logs ")
	if v := h.view(); v.Windows[1].Label != "logs" || v.ActiveWindowID != v.Windows[1].WindowID {
		t.Errorf("renamed the wrong window: %+v", v.Windows)
	}
	// ctrl+shift+1 goes back to the first.
	h.send(kitty('1'))
	h.waitFor("the first tab", func(string) bool { v := h.view(); return v.ActiveWindowID == v.Windows[0].WindowID })
}

// covers: TUI-KEY-002
func TestUIPerformedFromOutside(t *testing.T) {
	h := startUI(t, "/bin/cat")
	var clients struct {
		Clients []struct {
			ID string `json:"client_id"`
		} `json:"clients"`
	}
	h.call("client.list", nil, &clients)
	ui := ""
	for _, c := range clients.Clients {
		if c.ID != h.c.Welcome.Client.ID {
			ui = c.ID
		}
	}
	h.call("client.perform", map[string]any{"client_id": ui, "action": "ui.new_tab"}, nil)
	h.waitFor("the tab", func(string) bool { return len(h.view().Windows) == 2 })
}

// covers: TUI-OPEN-002
func TestUIDetach(t *testing.T) {
	h := startUI(t, "/bin/cat")
	h.waitText(" work ")
	if !h.screen.AltScreen() {
		t.Error("the UI is not on the alternate screen")
	}
	h.send(kitty('q'))
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("detach: %v", err)
		}
		h.done <- err // for the cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("ctrl+shift+q did not detach")
	}
	if h.screen.AltScreen() {
		t.Error("the outer terminal was left on the alternate screen")
	}
	// The session keeps running.
	if v := h.view(); len(v.Windows) != 1 {
		t.Errorf("the session changed: %+v", v)
	}
}

// covers: TUI-OPEN-002
func TestUIStop(t *testing.T) {
	h := startUI(t, "/bin/cat")
	close(h.stop)
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("stop: %v", err)
		}
		h.done <- err
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not detach")
	}
}

// covers: TUI-OPEN-001
func TestUISessionEnds(t *testing.T) {
	h := startUI(t, "/bin/cat")
	h.call("session.destroy", map[string]any{"session_id": h.sid}, nil)
	select {
	case err := <-h.done:
		if !errors.Is(err, ErrSessionEnded) {
			t.Errorf("ended with %v", err)
		}
		h.done <- err
	case <-time.After(5 * time.Second):
		t.Fatal("the UI outlived its session")
	}
}

// covers: TUI-RENDER-003
func TestUIResize(t *testing.T) {
	h := startUI(t, "/bin/cat")
	h.waitText(" work ")
	h.screen.Resize(15, 4)
	h.resize <- [2]int{15, 4}
	h.waitText("make the")
	h.screen.Resize(110, 30)
	h.resize <- [2]int{110, 30}
	h.waitText(" work ")
}

// covers: TUI-KEY-001
func TestUIPasteStalls(t *testing.T) {
	h := startUIWith(t, Options{pasteDelay: 150 * time.Millisecond, pasteGiveUp: 600 * time.Millisecond},
		"/bin/sh", "-c", `stty -icanon -echo; printf '\033[?2004hready\r\n'; exec cat -v`)
	h.waitText("ready")
	// A paste that stalls: what came reaches the program, still a paste,
	// and so does the rest.
	h.send("\x1b[200~first")
	h.waitText("^[[200~first^[[201~")
	h.send("second\r\x1b[201~")
	h.waitText("^[[200~second")
	if strings.Contains(h.text(), "^[[201~^[[201~") {
		t.Error("a stray end marker reached the program")
	}
	// A paste whose end never comes is given up, and keys work again.
	h.send("\x1b[200~lost")
	h.waitText("^[[200~lost^[[201~")
	time.Sleep(700 * time.Millisecond)
	h.send("k")
	h.waitText("^[[201~k")
}

// Keys typed right after an action act on what it made: here a new tab,
// renamed at once, with the name typed before the question showed.
//
// covers: TUI-KEY-002
func TestUIKeysAfterAction(t *testing.T) {
	h := startUI(t, "/bin/cat")
	h.waitText(" work ")
	h.send(kitty('t') + kitty('r') + "fast\r")
	h.waitFor("the new tab named", func(string) bool {
		v := h.view()
		return len(v.Windows) == 2 && v.Windows[1].Label == "fast"
	})
	if v := h.view(); v.Windows[0].Label == "fast" {
		t.Errorf("the first tab was renamed: %q", v.Windows[0].Label)
	}
	// And keys after a local one: the palette opens before they arrive.
	h.send(kitty('p') + "zoom\x1b")
	h.waitFor("the palette to close", func(s string) bool { return !strings.Contains(s, "Actions") })
	if strings.Contains(h.text(), "zoom") {
		t.Error("keys meant for the palette reached the pane")
	}
}

// A nemo server is told apart from a Rex server by server.version.
//
// covers: TUI-RENDER-004
func TestPaneProtocolOf(t *testing.T) {
	ep := testServerWith(t, "")
	c := testDial(t, ep, "test")
	if p, err := paneProtocolOf(context.Background(), c, 5*time.Second); p != pane.ProtocolNemo || err != nil {
		t.Errorf("%q %v", p, err)
	}
}
