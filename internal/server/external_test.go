// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Read the child's bootstrap variables before TestMain clears REX_*.
var testPluginMode = os.Getenv("NEMO_TEST_PLUGIN")
var testPluginPipes = os.Getenv("REX_PLUGIN_PIPES")

// Run as a separate program so this exercises the actual inherited pipes,
// reader and data socket rather than calling a Go handler directly.
func TestExternalProgram(t *testing.T) {
	if testPluginMode != "yes" {
		return
	}
	if testPluginPipes != "3,4" {
		os.Exit(3)
	}
	in := json.NewDecoder(os.NewFile(3, "input"))
	out := json.NewEncoder(os.NewFile(4, "output"))
	var socket string
	var seq int
	var made, restored bool
	var lastKeys string
	var calls int
	var state map[string]any
	for {
		var m struct {
			Type, Method, Action string
			Event                struct {
				Type    string
				Payload json.RawMessage
			}
			ID             uint64
			Seq            int
			Args, Settings map[string]any
			Endpoint       string `json:"data_endpoint"`
			Token          string
			Caller         struct {
				ID string `json:"client_id"`
			}
			Dir string
		}
		if in.Decode(&m) != nil {
			return
		}
		var res any = o()
		switch m.Type {
		case "hello":
			if m.Settings["word"] != "private-value" {
				os.Exit(4)
			}
			socket = m.Endpoint
			_ = out.Encode(json.RawMessage(`{"type":"welcome","api_revision":77,"version":"test","creators":[{"name":"org.example.echo","title":"Echo","description":"Example","flavors":[{"name":"card","title":"Card","flavor":"org.example.echo.card","ui":["terminal"],"options_schema":{"type":"object"}}],"api":{"keys":[{"key":"d","action":"run"}],"methods":{"check":{"input_schema":{"type":"object"},"output_schema":{"type":"object"},"actions":[{"name":"run","title":"Run"}]}}}}]}`))
			continue
		case "block.event":
			if m.Seq <= seq {
				os.Exit(5)
			}
			seq = m.Seq
			if m.Event.Type == "keys_changed" {
				lastKeys = string(m.Event.Payload)
			}
			continue
		case "block.create":
			made = m.Caller.ID != ""
			state = map[string]any{"n": 1}
		case "block.restore":
			restored = true
			data, err := os.ReadFile(filepath.Join(m.Dir, "saved.json"))
			if err != nil || json.Unmarshal(data, &state) != nil {
				os.Exit(9)
			}
		case "block.call":
			calls++
			res = o("action", m.Action, "method", m.Method, "keys", lastKeys, "calls", calls, "made", made, "restore", restored, "caller", m.Caller.ID, "seq", seq, "word", m.Args["word"], "pid", os.Getpid(), "state", state)
		case "terminal.open":
			go func(token string) {
				c, e := net.DialTimeout("unix", socket, time.Second)
				if e != nil {
					return
				}
				defer c.Close()
				raw, _ := base64.RawURLEncoding.DecodeString(token)
				_, _ = c.Write(append([]byte{1}, raw...))
				r := bufio.NewReader(c)
				for {
					var head [5]byte
					if _, e := io.ReadFull(r, head[:]); e != nil {
						return
					}
					n := binary.BigEndian.Uint32(head[1:])
					if n > 1<<20 {
						return
					}
					data := make([]byte, n)
					if _, e := io.ReadFull(r, data); e != nil {
						return
					}
					if head[0] == 1 {
						_, _ = fmt.Fprintf(c, "Received %s\r\n", data)
					}
				}
			}(m.Token)
		case "shutdown":
			return
		case "block.snapshot":
			b, _ := json.Marshal(state)
			if err := os.WriteFile(filepath.Join(m.Dir, "saved.json"), b, 0600); err != nil {
				os.Exit(8)
			}
		case "block.close":
		default:
			continue
		}
		_ = out.Encode(o("type", "reply", "id", m.ID, "result", res))
	}
}

// covers: PLUG-PROCESS-001
func TestProcessBlock(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	init := filepath.Join(t.TempDir(), "init.lua")
	config := fmt.Sprintf(`rex.plugin{name="partner", command={%q,"-test.run=^TestExternalProgram$"},env={NEMO_TEST_PLUGIN="yes",GORACE="atexit_sleep_ms=0"}, settings={word="private-value"}}`, exe)
	if err := os.WriteFile(init, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = init })
	c := dial(t, ts)
	s := c.createSession("test", cmdBlock("/bin/sleep", "60")).SessionID
	var status json.RawMessage
	c.call("server.status", o(), &status)
	if !strings.Contains(string(status), "org.example.echo") || strings.Contains(string(status), "private-value") || strings.Contains(string(status), "NEMO_TEST_PLUGIN") {
		t.Fatalf("status %s", status)
	}
	var made struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "org.example.echo.card"), &made)
	req := func() obj { return o("session_id", s, "block_id", made.ID) }
	call := func(method string, args obj, out any) {
		t.Helper()
		c.call("block.method", append(req(), kv{"method", method}, kv{"args", args}), out)
	}
	type reply struct {
		State                struct{ N int }
		Action, Method, Keys string
		Calls                int
		Made, Restore        bool
		Caller, Word         string
		Seq, PID             int
	}
	var got reply
	call("check", o("word", "something"), &got)
	if !got.Made || got.Caller == "" || got.Word != "something" || got.Seq < 2 {
		t.Fatalf("unexpected reply %#v", got)
	}
	// covers: PLUG-ACTION-001
	var action struct{ Result reply }
	c.call("client.action", append(req(), kv{"action", "org.example.echo.run"}), &action)
	if action.Result.Method != "check" || action.Result.Action != "run" || action.Result.Calls != 2 {
		t.Fatalf("action %+v", action.Result)
	}
	config += "\n" + `rex.bind("u","org.example.echo.run")`
	if err := os.WriteFile(init, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	c.call("server.config_reload", o(), nil)
	c.call("client.key", append(req(), kv{"key", keyEv("key_u", "", 117, "press")}), nil)
	call("check", o(), &got)
	if got.Calls != 4 || !strings.Contains(got.Keys, `"key":"u"`) || !strings.Contains(got.Keys, `"default":true`) {
		t.Fatalf("binding update %+v", got)
	}
	call("write", o("data", "test input"), nil)
	for until := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var f struct{ Content string }
		call("format", o(), &f)
		if strings.Contains(f.Content, "Received test input") {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("plugin terminal: %q", f.Content)
		}
	}
	// covers: PLUG-CATALOG-001
	scratch := ts.srv.programIndex().creators["org.example.echo"].proc.Scratch
	pending, err := net.Dial("unix", filepath.Join(scratch, "io.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Close()
	c.call("server.plugin_restart", o("name", "partner"), nil)
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Errorf("old scratch should be gone, stat=%v", err)
	}
	_ = pending.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := pending.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Errorf("pending stream: %v", err)
	}
	var after reply
	c.call("org.example.echo.check", append(req(), kv{"args", o()}), &after)
	if !strings.Contains(after.Keys, `"key":"u"`) || after.State.N != 1 || !after.Restore || after.PID == got.PID || after.Caller != got.Caller {
		t.Fatalf("restart %#v, was %#v", after, got)
	}
	c.call("server.config_reload", o(), nil)
	var same reply
	call("check", o(), &same)
	if same.PID != after.PID {
		t.Fatal("unmodified command restarted")
	}
}
