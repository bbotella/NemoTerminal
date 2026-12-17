// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
)

const attachKeysLua = `
local function put(ctx, s)
  rex.call("block.method", { session_id = ctx.session_id, block_id = ctx.block_id, method = "write", args = { data = s } })
end
rex.action{ name = "mark", title = "Mark", run = function(ctx, args) put(ctx, args.text or "<ACT>") end }
rex.bind("ctrl+g", function(ctx, ev) put(ctx, "<G>") return true end)
rex.bind("ctrl+b>x", function(ctx, ev) put(ctx, "<BX:" .. ev.prefix[1] .. ">") return true end)
rex.bind("ctrl+b>ctrl+b", "pane.send_key", { key = "ctrl+b" })
rex.bind("ctrl+b>w", "mark")
rex.bind("ctrl+n", "pane.zoom")
rex.bind("ctrl+e", "client.mode.enter", { name = "vi" })
rex.mode("vi", { exclusive = true })
rex.bind("vi/j", "mark", { text = "<J>" })
`

// covers: ATTACH-KEYS-001, ATTACH-KEYS-002, ATTACH-KEYS-003, ATTACH-KEYS-004, KEY-MATCH-001, KEY-MATCH-002, KEY-MATCH-003, KEY-FN-001
func TestAttachKeyBindings(t *testing.T) {
	g, c := ghosttyServerWith(t, func(dir string, cfg *server.Config) {
		path := filepath.Join(dir, "init.lua")
		if err := os.WriteFile(path, []byte(attachKeysLua), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.ConfigPath = path
	})
	sid, bid := attachSession(t, c, "echo READY-KEYS; exec cat", "READY-KEYS")
	master, tty, screen := openPTY(t, 100, 30)
	done := runAttach(t, g, tty, tty, sid, bid)
	attachWaitFor(t, 5*time.Second, "the snapshot", func() bool { return strings.Contains(screen.String(), "READY-KEYS") })

	text := func() string { return blockText(t, c, sid, bid) }
	typeIn := func(s string) {
		t.Helper()
		if _, err := master.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what, want string) {
		t.Helper()
		attachWaitFor(t, 5*time.Second, what, func() bool { return strings.HasSuffix(strings.TrimRight(text(), "\n"), want) })
	}

	typeIn("ab")
	expect("unbound keys to pass", "ab")
	typeIn("\x07") // ctrl+g: a function that takes the key
	expect("the function binding to run", "ab<G>")
	typeIn("\x02")
	time.Sleep(100 * time.Millisecond)
	typeIn("x") // ctrl+b x: a sequence bound to a function
	expect("the sequence's function to run with its prefix", "ab<G><BX:ctrl+b>")
	typeIn("\x02y") // an unbound continuation: only the last key passes
	expect("the last key of an unmatched sequence to pass", "<BX:ctrl+b>y")
	typeIn("\x02\x02") // pane.send_key
	expect("pane.send_key to type ctrl+b", "y^B")
	typeIn("\x02w") // a config action
	expect("the action to run", "^B<ACT>")
	typeIn("\x0e") // bound to a client action attach cannot perform
	expect("a key bound to an action attach lacks to pass", "<ACT>^N")
	typeIn("\x05jk") // enter the exclusive mode; j is bound, k is not
	expect("the mode's binding to run", "^N<J>")
	typeIn("\x1b") // Escape leaves the mode
	time.Sleep(200 * time.Millisecond)
	typeIn("k")
	expect("keys to pass after leaving the mode", "^N<J>k")
	typeIn("\x1b[200~\x07pasted\x1b[201~") // a paste is never matched
	expect("pasted text to pass unchanged", "k^[[200~^Gpasted^[[201~")
	typeIn("z\x1dAFTER")
	if err := waitAttach(t, done, 5*time.Second); err != nil {
		t.Fatalf("attach after Ctrl-] = %v, want success", err)
	}
	expect("bytes before the detach key to be sent", "^[[201~z")
	if strings.Contains(text(), "AFTER") {
		t.Error("bytes after Ctrl-] reached the block")
	}
}

// covers: ATTACH-KEYS-001
func TestAttachNoBindingsRelaysRaw(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, bid := attachSession(t, c, "echo READY-RAW; exec cat", "READY-RAW")
	master, tty, screen := openPTY(t, 80, 24)
	done := runAttach(t, g, tty, tty, sid, bid)
	attachWaitFor(t, 5*time.Second, "the snapshot", func() bool { return strings.Contains(screen.String(), "READY-RAW") })
	// With no bindings a lone ESC is not held back: it reaches the block at
	// once, with no pause for the rest of a sequence.
	if _, err := master.Write([]byte("q\x07\x1b")); err != nil {
		t.Fatal(err)
	}
	attachWaitFor(t, 5*time.Second, "raw bytes to pass", func() bool { return strings.Contains(blockText(t, c, sid, bid), "q^G^[") })
	if _, err := master.Write([]byte{detachKey}); err != nil {
		t.Fatal(err)
	}
	if err := waitAttach(t, done, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}
