// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// pluginEnv points the server and client configuration at separate
// scratch directories and returns their plugins directories.
func pluginEnv(t *testing.T) (server, client string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("NEMO_CONFIG", filepath.Join(dir, "server", "init.lua"))
	t.Setenv("REX_CONFIG", "")
	t.Setenv("NEMO_CONFIG_DIR", filepath.Join(dir, "client"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	return filepath.Join(dir, "server", "plugins"), filepath.Join(dir, "client", "plugins")
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pluginRepo makes a git repository holding a plugin of kind "both".
func pluginRepo(t *testing.T, version string) string {
	t.Helper()
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q", "-b", "main")
	writePluginFiles(t, repo, version)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "v"+version)
	return repo
}

func writePluginFiles(t *testing.T, dir, version string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "plugin.json"), `{"name":"tally","version":"`+version+`","description":"counts\u001b[2J tabs","kind":"both","api":1}`)
	writeFile(t, filepath.Join(dir, "server.lua"), "-- "+version+"\n")
	writeFile(t, filepath.Join(dir, "client.lua"), "-- "+version+"\n")
}

func readLock(t *testing.T, dir string) clientcore.PluginLock {
	t.Helper()
	l, err := clientcore.ReadPluginLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// covers: TUI-PLUG-005
func TestPluginInstallGit(t *testing.T) {
	sdir, cdir := pluginEnv(t)
	repo := pluginRepo(t, "1.0")
	gitRun(t, repo, "tag", "v1")
	c1 := gitRun(t, repo, "rev-parse", "HEAD")

	// Not agreed to: nothing installed.
	code, out, errs := nemo(t, "plugin", "install", repo)
	if code == 0 || !strings.Contains(errs, "nothing was installed") || !strings.Contains(out, "tally 1.0 (both plugin)") {
		t.Fatalf("%d\n%s\n%s", code, out, errs)
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("the manifest's escape reached the terminal: %q", out)
	}
	if _, err := os.Stat(filepath.Join(sdir, "tally")); err == nil {
		t.Fatal("installed without asking")
	}

	code, out, errs = nemo(t, "plugin", "install", "--yes", repo+"@v1")
	if code != 0 || !strings.Contains(out, "installed tally 1.0") {
		t.Fatalf("%d\n%s\n%s", code, out, errs)
	}
	for _, d := range []string{sdir, cdir} {
		e := readLock(t, d).Plugins["tally"]
		if e == nil || e.Commit != c1 || e.Ref != "v1" || e.Tree == "" || e.Source != repo || e.Version != "1.0" {
			t.Fatalf("%s: %+v", d, e)
		}
		if _, err := os.Stat(filepath.Join(d, "tally", ".git")); err == nil {
			t.Errorf("%s: .git was copied", d)
		}
		found, _, _ := clientcore.DiscoverPlugins(d)
		if len(found) != 1 || found[0].Err != nil {
			t.Fatalf("%s: %+v", d, found)
		}
	}

	// Again: refused without --force.
	if code, _, errs = nemo(t, "plugin", "install", "-y", repo); code == 0 || !strings.Contains(errs, "already in") {
		t.Errorf("%d %s", code, errs)
	}

	// A new commit: the tag stays put.
	writePluginFiles(t, repo, "1.1")
	gitRun(t, repo, "commit", "-q", "-am", "v1.1")
	c2 := gitRun(t, repo, "rev-parse", "HEAD")
	if code, out, errs = nemo(t, "plugin", "update", "-y", "tally"); code != 0 || strings.Count(out, "tally 1.0 is up to date") != 2 {
		t.Fatalf("%d\n%s\n%s", code, out, errs)
	}

	// Changed files are refused, then put back by update.
	writeFile(t, filepath.Join(sdir, "tally", "server.lua"), "-- changed\n")
	_, out, _ = nemo(t, "plugin", "ls")
	if !strings.Contains(out, "broken") || !strings.Contains(out, "no longer match") {
		t.Fatalf("ls:\n%s", out)
	}
	if code, out, errs = nemo(t, "plugin", "update", "-y", "tally"); code != 0 || !strings.Contains(out, "putting them back") {
		t.Fatalf("%d\n%s\n%s", code, out, errs)
	}
	if b, _ := os.ReadFile(filepath.Join(sdir, "tally", "server.lua")); string(b) != "-- 1.0\n" {
		t.Errorf("server.lua: %q", b)
	}

	// Following the branch: update moves to the newest commit.
	if code, _, errs = nemo(t, "plugin", "install", "-y", "--force", "--ref", "main", repo); code != 0 {
		t.Fatalf("%d %s", code, errs)
	}
	if e := readLock(t, sdir).Plugins["tally"]; e.Commit != c2 || e.Version != "1.1" {
		t.Errorf("%+v", e)
	}
	writePluginFiles(t, repo, "1.2")
	gitRun(t, repo, "commit", "-q", "-am", "v1.2")
	c3 := gitRun(t, repo, "rev-parse", "HEAD")
	// Declined: kept.
	if code, out, _ = nemo(t, "plugin", "update", "tally"); code != 0 || !strings.Contains(out, "tally 1.1 → 1.2") || !strings.Contains(out, "kept as it was") {
		t.Fatalf("%d\n%s", code, out)
	}
	if code, out, _ = nemo(t, "plugin", "update", "-y"); code != 0 || !strings.Contains(out, "updated tally to 1.2") {
		t.Fatalf("%d\n%s", code, out)
	}
	if e := readLock(t, cdir).Plugins["tally"]; e.Commit != c3 {
		t.Errorf("%+v", e)
	}

	// Turned off and on: the lock records it, and update keeps it.
	if code, out, _ = nemo(t, "plugin", "disable", "tally"); code != 0 || !strings.Contains(out, "tally is off") {
		t.Fatalf("%d %s", code, out)
	}
	var rows []pluginRow
	_, out, _ = nemo(t, "plugin", "ls", "--json")
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 || rows[0].State != "disabled" {
		t.Fatalf("%v %s", err, out)
	}
	nemo(t, "plugin", "enable", "tally")
	if readLock(t, sdir).Plugins["tally"].Disabled {
		t.Error("still off")
	}

	// Removed from both, lock entries too.
	if code, _, _ = nemo(t, "plugin", "remove", "tally"); code == 0 {
		t.Error("removed without asking")
	}
	if code, out, _ = nemo(t, "plugin", "remove", "-y", "tally"); code != 0 || !strings.Contains(out, "removed tally") {
		t.Fatalf("%d %s", code, out)
	}
	for _, d := range []string{sdir, cdir} {
		if _, err := os.Stat(filepath.Join(d, "tally")); err == nil || readLock(t, d).Plugins["tally"] != nil {
			t.Errorf("%s: still there", d)
		}
	}
	if _, out, _ = nemo(t, "plugin", "ls"); !strings.Contains(out, "no plugins") {
		t.Errorf("ls: %s", out)
	}
}

// A plugin placed by hand can be turned off; it has nothing to update.
//
// covers: TUI-PLUG-005
func TestPluginByHand(t *testing.T) {
	sdir, _ := pluginEnv(t)
	pd := filepath.Join(sdir, "mine")
	os.MkdirAll(pd, 0o755)
	writeFile(t, filepath.Join(pd, "plugin.json"), `{"name":"mine","version":"0","kind":"server","api":1}`)
	writeFile(t, filepath.Join(pd, "server.lua"), "")
	nemo(t, "plugin", "disable", "mine")
	if e := readLock(t, sdir).Plugins["mine"]; e == nil || !e.Disabled || e.Source != "" {
		t.Fatalf("%+v", e)
	}
	if _, out, _ := nemo(t, "plugin", "update", "mine"); !strings.Contains(out, "placed by hand") {
		t.Errorf("%s", out)
	}
	nemo(t, "plugin", "enable", "mine")
	if e := readLock(t, sdir).Plugins["mine"]; e != nil {
		t.Errorf("an empty entry stayed: %+v", e)
	}
	if code, _, errs := nemo(t, "plugin", "disable", "../x"); code == 0 || errs == "" {
		t.Errorf("a bad name was taken")
	}
}

type tarEntry struct {
	name, body string
	typ        byte
	link       string
}

func makeTarball(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: e.typ, Linkname: e.link}
		if e.typ == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

// covers: TUI-PLUG-005
func TestPluginInstallTarball(t *testing.T) {
	_, cdir := pluginEnv(t)
	good := makeTarball(t, []tarEntry{
		{name: "glance-1.0/", typ: tar.TypeDir},
		{name: "glance-1.0/plugin.json", body: `{"name":"glance","version":"1.0","kind":"client","api":1}`},
		{name: "glance-1.0/client.lua", body: "-- hi\n"},
	})
	files := map[string][]byte{
		"/glance.tar.gz": good,
		"/escape.tgz": makeTarball(t, []tarEntry{
			{name: "plugin.json", body: `{"name":"escape","version":"1","kind":"client","api":1}`},
			{name: "client.lua", body: ""},
			{name: "../outside", body: "x"},
		}),
		"/link.tgz": makeTarball(t, []tarEntry{
			{name: "plugin.json", body: `{"name":"link","version":"1","kind":"client","api":1}`},
			{name: "client.lua", typ: tar.TypeSymlink, link: "/etc/passwd"},
		}),
		"/newer.tgz": makeTarball(t, []tarEntry{
			{name: "plugin.json", body: `{"name":"newer","version":"1","kind":"client","api":99}`},
			{name: "client.lua", body: ""},
		}),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()

	code, out, errs := nemo(t, "plugin", "install", "-y", srv.URL+"/glance.tar.gz")
	if code != 0 || !strings.Contains(out, "pin: sha256 ") || strings.Contains(out, "server plugins") {
		t.Fatalf("%d\n%s\n%s", code, out, errs)
	}
	e := readLock(t, cdir).Plugins["glance"]
	if e == nil || len(e.SHA256) != 64 || e.Commit != "" || e.Tree == "" {
		t.Fatalf("%+v", e)
	}
	if b, _ := os.ReadFile(filepath.Join(cdir, "glance", "client.lua")); string(b) != "-- hi\n" {
		t.Errorf("client.lua: %q", b)
	}
	// A client plugin does not go to the server's directory.
	if _, out, _ = nemo(t, "plugin", "ls"); strings.Count(out, "\nglance ") != 1 {
		t.Errorf("ls:\n%s", out)
	}
	if _, out, _ = nemo(t, "plugin", "update", "-y"); !strings.Contains(out, "glance 1.0 is up to date") {
		t.Errorf("update:\n%s", out)
	}
	// Downloaded again with other bytes: updated.
	files["/glance.tar.gz"] = makeTarball(t, []tarEntry{
		{name: "plugin.json", body: `{"name":"glance","version":"1.1","kind":"client","api":1}`},
		{name: "client.lua", body: "-- hi again\n"},
	})
	if _, out, _ = nemo(t, "plugin", "update", "-y", "glance"); !strings.Contains(out, "updated glance to 1.1") {
		t.Errorf("update:\n%s", out)
	}

	// Plain http to another machine is refused, or taken with --insecure.
	for _, s := range []string{"http://example.org/x.tgz", "ftp://example.org/x.git", "git://example.org/x.git",
		"http://example.org/%zz", "git://example.org/a%zz", "http://example.org:8x/x", "HTTP://example.org/x.git",
		"http::http://example.org/x", "ext::sh -c x"} {
		if err := checkTransport(s, false); err == nil {
			t.Errorf("%s was taken", s)
		}
	}
	for _, s := range []string{"https://example.org/x.tgz", "git@example.org:x.git", "/srv/x.git", "http://[::1]:8/x.tgz"} {
		if err := checkTransport(s, false); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	if code, _, errs := nemo(t, "plugin", "install", "-y", "git://example.org/x.git"); code == 0 || !strings.Contains(errs, "--insecure") {
		t.Errorf("git://: %d %s", code, errs)
	}
	// A redirect to plain http elsewhere is refused too.
	redirect := httptest.NewServer(http.RedirectHandler("http://example.invalid/x.tgz", http.StatusFound))
	defer redirect.Close()
	if code, _, errs := nemo(t, "plugin", "install", "-y", redirect.URL+"/x.tgz"); code == 0 || !strings.Contains(errs, "--insecure") {
		t.Errorf("redirect: %d %s", code, errs)
	}

	for path, want := range map[string]string{
		"/escape.tgz":  "outside the plugin",
		"/link.tgz":    "not a file or a directory",
		"/newer.tgz":   "needs plugin API 99",
		"/missing.tgz": "404",
	} {
		code, _, errs := nemo(t, "plugin", "install", "-y", srv.URL+path)
		if code == 0 || !strings.Contains(errs, want) {
			t.Errorf("%s: %d %s", path, code, errs)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cdir), "outside")); err == nil {
		t.Error("a file was written outside")
	}
	entries, _ := os.ReadDir(cdir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".install") {
			t.Errorf("left behind: %s", e.Name())
		}
	}
}
