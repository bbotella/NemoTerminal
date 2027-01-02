// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// covers: CLI-OPEN-001
func TestOpenItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example #1.txt")
	if err := os.WriteFile(path, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := openArgument(path)
	if err != nil || !strings.HasSuffix(a.URL, "/example%20%231.txt") {
		t.Fatalf("file argument %+v %v", a, err)
	}
	for _, v := range []struct {
		q, host string
		port    int
	}{
		{"https://example.invalid/?redirect_uri=http%3A%2F%2F127.0.0.1%3A8540%2Fcb", "127.0.0.1", 8540},
		{"https://example.invalid/?callback=http://localhost:9040", "localhost", 9040},
		{"https://example.invalid/?callback=http://[::1]:9100", "::1", 9100},
		{"http://127.0.0.1:3031", "", 0},
		{"https://example.invalid/?redirect_uri=http://localhost.example.invalid:7000/login", "", 0},
		{"https://example.invalid/?callback=http://localhost:0", "", 0},
		{"https://example.invalid/?redirect_uri=https://example.invalid:8000", "", 0},
	} {
		a, e := openArgument(v.q)
		if e != nil || a.URL != v.q || (v.host == "") != (a.Forward == nil) || a.Forward != nil && (a.Forward.Port != v.port || a.Forward.Host != v.host) {
			t.Errorf("url %q: %+v %v", v.q, a, e)
		}
	}
	for _, p := range []string{filepath.Dir(path), path + ".missing"} {
		if _, e := openArgument(p); e == nil {
			t.Errorf("accepted %q", p)
		}
	}
}

// covers: CLI-OPEN-001
func TestAppOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REX_APP", "/not-the-selected-app")
	bin := filepath.Join(dir, "client")
	t.Setenv("NEMO_APP", bin)
	log := filepath.Join(dir, "log")
	t.Setenv("NEMO_TEST_LOG", log)
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$#\" \"$1\" >\"$NEMO_TEST_LOG\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	folder := filepath.Join(dir, "two words")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{bin, bin + "-missing"} {
		if code, _, _ := nemo(t, "app", arg); code != 2 {
			t.Fatalf("validation: %d", code)
		}
	}
	if code, _, stderr := nemo(t, "app", folder); code != 0 {
		t.Fatalf("launch %d: %s", code, stderr)
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(log)
		if string(b) == "1\n"+folder+"\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("args %q", b)
		}
	}
}
