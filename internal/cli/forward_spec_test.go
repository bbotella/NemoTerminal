// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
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
		{"*:8080:db:5432", false, "fwd -L *:8080:db:5432", "com.superlogical.tunnel.dial"},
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
