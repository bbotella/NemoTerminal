// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strconv"
	"strings"
	"testing"
)

// TestParseForward checks the forms and labels of FWD-CLI-SPEC-001 against
// what the reference's CLI labels its blocks.
func TestParseForward(t *testing.T) {
	ok := []struct {
		in     string
		remote bool
		label  string
		flavor string
	}{
		{"0:127.0.0.1:5432", false, "fwd -L 127.0.0.1:0:127.0.0.1:5432", "com.superlogical.tunnel.dial"},
		{"localhost:8080:db:5432", false, "fwd -L 127.0.0.1:8080:db:5432", "com.superlogical.tunnel.dial"},
		{"*:8080:db:5432", false, "fwd -L 0.0.0.0:8080:db:5432", "com.superlogical.tunnel.dial"},
		{"[::1]:8080:[::1]:22", false, "fwd -L [::1]:8080:[::1]:22", "com.superlogical.tunnel.dial"},
		{"/tmp/a.sock:/tmp/rx/../b.sock", false, "fwd -L /tmp/a.sock:/tmp/b.sock", "com.superlogical.tunnel.dial"},
		{"0:~/b.sock", false, "fwd -L 127.0.0.1:0:~/b.sock", "com.superlogical.tunnel.dial"},
		{"9000:localhost:3000", true, "fwd -R 127.0.0.1:9000:localhost:3000", "com.superlogical.tunnel.listen"},
		{"/tmp/r.sock:/tmp/l.sock", true, "fwd -R /tmp/r.sock:/tmp/l.sock", "com.superlogical.tunnel.listen"},
	}
	for _, c := range ok {
		f, err := parseForward(c.in, c.remote)
		if err != nil {
			t.Errorf("parseForward(%q, %v): %v", c.in, c.remote, err)
			continue
		}
		if f.label() != c.label || f.flavor() != c.flavor {
			t.Errorf("parseForward(%q, %v) = %q %s, want %q %s", c.in, c.remote, f.label(), f.flavor(), c.label, c.flavor)
		}
	}
	bad := []struct {
		in     string
		remote bool
		msg    string
	}{
		{"8080", false, "want [bind_address:]port:host:hostport"},
		{"a:b:c:d:e", false, "want [bind_address:]port:host:hostport"},
		{"::1:0:h:22", false, "want [bind_address:]port:host:hostport"},
		{"x:h:1", false, `listen port: "x" is not a number from 0 to 65535`},
		{"70000:h:1", false, `listen port: "70000" is not a number from 0 to 65535`},
		{"0:h:0", false, `host port: "0" is not a number from 1 to 65535`},
		{"nope:0:h:1", false, `bind address "nope" is not an IP address, localhost or *`},
		{"0:rel/x.sock", false, `the socket "rel/x.sock" is on the server`},
		{"rel/x.sock:h:1", true, `the socket "rel/x.sock" is on the server`},
	}
	for _, c := range bad {
		_, err := parseForward(c.in, c.remote)
		if err == nil || !strings.Contains(err.Error(), c.msg) || !strings.HasPrefix(err.Error(), `forward "`+c.in+`": `) {
			t.Errorf("parseForward(%q, %v) = %v, want an error with %q", c.in, c.remote, err, c.msg)
		}
	}
	// Only a forward with a fixed listening end may be taken over.
	for in, want := range map[string]bool{"0:h:1": false, "8080:h:1": true, "/tmp/a.sock:h:1": true} {
		if f, _ := parseForward(in, false); f.adoptable() != want {
			t.Errorf("parseForward(%q).adoptable() = %v", in, !want)
		}
	}
}

// TestParseTarget checks the targets of FWD-CLI-OPEN-001.
func TestParseTarget(t *testing.T) {
	ok := []struct{ in, host, shown string }{
		{"8080", "localhost:8080", "http://localhost:9:"},
		{"db:5432", "db:5432", "http://localhost:9:"},
		{"[::1]:80", "::1:80", "http://localhost:9:"},
		{"http://h/app?x=1#f", "h:80", "http://localhost:9/app?x=1#f"},
		{"HTTPS://H/x", "H:443", "https://localhost:9/x"},
		{"postgres://u@db/app", "db:5432", "postgres://u@localhost:9/app"},
		{"http:///x", "localhost:80", "http://localhost:9/x"},
	}
	for _, c := range ok {
		tg, err := parseTarget(c.in)
		if err != nil {
			t.Errorf("parseTarget(%q): %v", c.in, err)
			continue
		}
		if got := tg.host + ":" + strconv.Itoa(int(tg.port)); got != c.host {
			t.Errorf("parseTarget(%q) goes to %s, want %s", c.in, got, c.host)
		}
		if got := tg.shown("localhost", "9", true); got != strings.TrimSuffix(c.shown, ":") {
			t.Errorf("parseTarget(%q) shows %s, want %s", c.in, got, strings.TrimSuffix(c.shown, ":"))
		}
	}
	for _, in := range []string{"web", "0", "65536", "8080/x", "block:01a28a6c-cb36-7e05-9f4a-a045a8f52288"} {
		if _, err := parseTarget(in); err != errNotTarget {
			t.Errorf("parseTarget(%q) = %v, want a block", in, err)
		}
	}
	for in, msg := range map[string]string{
		"foo://h":     "does not know the usual port for foo",
		"h:0":         `port "0" is not a number from 1 to 65535`,
		"h:80/x":      `port "80/x" is not`,
		":8080":       "want a URL, host:port or port",
		"b-::1":       "want a URL, host:port or port",
		"http://h:ab": `invalid port`,
	} {
		if _, err := parseTarget(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("parseTarget(%q) = %v, want %q", in, err, msg)
		}
	}
	for ip, want := range map[string]string{"127.0.0.1": "localhost", "0.0.0.0": "W", "::": "W", "::1": "::1", "127.0.0.2": "127.0.0.2"} {
		if got := listenHost(ip, "W"); got != want {
			t.Errorf("listenHost(%q) = %q, want %q", ip, got, want)
		}
	}
}
