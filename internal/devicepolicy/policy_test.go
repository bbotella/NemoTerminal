// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package devicepolicy

import (
	"os"
	"path/filepath"
	"testing"
)

// covers: OPS-PREVIEW-001
func TestPolicyMerge(t *testing.T) {
	file := func(data string) source {
		return source{store: Store{Kind: "file", Location: "test"}, data: []byte(data)}
	}
	a := file(`{
 // sample
 "version":1,"allow_tailscale":false,
 "websocket_origins":["Site.test","another.test",],
 "managed_by":"Example // Inc", /* ignored */ "new_setting":1,
 }`)
	b := file(`{"version":1,"allow_tailscale":true,"allow_network_plugins":false,"websocket_origins":["site.test"]}`)
	for _, pair := range [][]source{{a, b}, {b, a}} {
		p := merge("1.0.0", pair)
		if !p.Managed || p.Untrusted || p.Tailscale.Allowed || p.NetworkPlugins.Allowed || !p.Anonymous.Allowed || p.ManagedBy != "Example // Inc" || len(p.Warnings) != 1 || p.Origins.Any || len(p.Origins.Patterns) != 1 {
			t.Fatalf("%+v", p)
		}
	}
	for _, raw := range []string{
		`{"version":1,"allow_pairing":"yes"}`, `{"version":1,"allow_pairing":null}`,
		`{"version":1,"allow_pairing":true,"allow_pairing":false}`, "not json", `{"version":2}`,
		`{"version":1}/*`,
	} {
		p := merge("0.1.0", []source{a, file(raw)})
		if !p.Untrusted || p.Pairing.Allowed || p.Anonymous.Allowed || p.NetworkPlugins.Allowed || p.Origins.Any {
			t.Error(raw, p)
		}
	}
	p := merge("1.1.0-preview.5", []source{file(`{"version":1,"minimum_version":"1.1.0"}`)})
	if p.Remote.Allowed || p.Untrusted {
		t.Fatal(p)
	}
	p = merge("1.1.0", []source{file(`{"version":1,"allow_remote_access":false}`)})
	if p.Tailscale.Allowed || p.Anonymous.Allowed || p.Pairing.Allowed || p.NetworkPlugins.Allowed {
		t.Fatal(p)
	}
}

// covers: OPS-PREVIEW-001
func TestStoreFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "policy")
	if s := readFile(file); s.store.State != "absent" {
		t.Fatal(s.store)
	}
	if e := os.WriteFile(file, []byte(`{"version":1}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(file, 0666); e != nil {
		t.Fatal(e)
	}
	if s := readFile(file); s.err == nil {
		t.Fatal("accepted writable policy")
	}
	link := filepath.Join(dir, "link")
	if e := os.Symlink(file, link); e != nil {
		t.Fatal(e)
	}
	if s := readFile(link); s.err == nil {
		t.Fatal("accepted symlink")
	}
}
