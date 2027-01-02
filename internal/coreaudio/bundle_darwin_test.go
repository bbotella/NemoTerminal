// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package coreaudio

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// covers: MEDIA-HAL-001, MEDIA-HAL-002
func TestHALBundle(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "../../platform/macos/NemoAudio/build.sh", dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build and native host: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "1,000,000 concurrent frames") {
		t.Fatal("native host did not complete")
	}
	src := filepath.Join(dir, BundleName)
	pin, err := Digest(t.Context(), src)
	if err != nil || len(pin) != 64 {
		t.Fatal("bundle digest", err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	install := func(src, pin string) (bool, error) { return installAt(t.Context(), src, root, pin, os.Geteuid()) }
	if changed, e := install(src, ""); changed || e == nil {
		t.Fatal("unpinned payload")
	}
	if changed, e := install(src, "not-the-build"); changed || e == nil {
		t.Fatal("wrong payload")
	}
	dst := filepath.Join(root, BundleName)
	if _, e := os.Lstat(dst); !os.IsNotExist(e) {
		t.Fatal("unexpected install")
	}
	if changed, e := install(src, pin); !changed || e != nil {
		t.Fatal("stage", e)
	}
	if changed, e := install(src, pin); changed || e != nil {
		t.Fatal("not idempotent", e)
	}
	if got, e := Digest(t.Context(), dst); e != nil || got != pin {
		t.Fatal("copy changed", e)
	}
	// Upgrade to a new valid, pinned bundle. The helper is identical.
	info := filepath.Join(src, "Contents", "Info.plist")
	raw, e := os.ReadFile(info)
	if e != nil {
		t.Fatal(e)
	}
	data := strings.Replace(string(raw), "<string>1.0.0</string>", "<string>1.0.1</string>", 1)
	if e = os.WriteFile(info, []byte(data), 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = Digest(t.Context(), src); e == nil {
		t.Fatal("accepted changed Info.plist")
	}
	if raw, e := exec.CommandContext(t.Context(), "/usr/bin/codesign", "--force", "--sign", "-", "--timestamp=none", src).CombinedOutput(); e != nil {
		t.Fatal(e, string(raw))
	}
	newPin, e := Digest(t.Context(), src)
	if e != nil || newPin == pin {
		t.Fatal("missing second pin", e)
	}
	if changed, e := install(src, newPin); !changed || e != nil {
		t.Fatal("atomic update", e)
	}
	if changed, e := install(src, newPin); changed || e != nil {
		t.Fatal("update not idempotent", e)
	}
	outside := filepath.Join(dir, "external")
	if e = os.Rename(filepath.Join(src, Bridge), outside); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(src, Bridge)); e != nil {
		t.Fatal(e)
	}
	if changed, e := install(src, newPin); changed || e == nil {
		t.Fatal("accepted linked executable")
	}
	if got, e := Digest(t.Context(), dst); e != nil || got != newPin {
		t.Fatal("installed bundle changed on invalid update", e)
	}
	leftover, e := os.ReadDir(root)
	if e != nil || len(leftover) != 1 || leftover[0].Name() != BundleName {
		t.Fatal("staging leaked", e)
	}
}

// covers: MEDIA-HAL-002
func TestHALProbe(t *testing.T) {
	shell := func(script string) *exec.Cmd { return exec.CommandContext(t.Context(), "/bin/sh", "-c", script) }
	if ready, e := probe(shell("echo active")); !ready || e != nil {
		t.Fatal("active route", e)
	}
	if ready, e := probe(shell("echo ready")); ready || e != nil {
		t.Fatal("idle route", e)
	}
	if _, e := probe(shell("echo permission_required; exit 1")); e != problem("permission_required") {
		t.Fatal("permission diagnostic", e)
	}
	if _, e := probe(shell("echo ready; exit 1")); e == nil {
		t.Fatal("failed probe reported ready")
	}
	if granted, e := access(shell("echo granted")); !granted || e != nil {
		t.Fatal("granted")
	}
	if granted, e := access(shell("echo denied;exit 1")); granted || e != nil {
		t.Fatal("denied")
	}
	if granted, e := access(shell("echo granted;exit 1")); granted || e == nil {
		t.Fatal("permission error")
	}
}

// covers: MEDIA-HAL-002
func TestHALStream(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "lock")
	if e := os.WriteFile(name, nil, 0400); e != nil {
		t.Fatal(e)
	}
	shell := func(script string) (*exec.Cmd, context.Context, context.CancelFunc) {
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
		cmd.Dir = dir
		return cmd, ctx, cancel
	}
	cmd, _, cancel := shell("echo ready >&2; exec /bin/cat > samples")
	f, closeMic, e := stream(cmd, name, cancel, true)
	if e != nil {
		t.Fatal(e)
	}
	defer closeMic()
	if _, e := f.Write([]byte{0, 1, 2, 3}); e != nil {
		t.Fatal(e)
	}
	cmd, _, cancel = shell("exit 4")
	if _, _, e := stream(cmd, name, cancel, true); e != problem("busy") {
		t.Fatal("second stream", e)
	}
	closeMic()
	if b, e := os.ReadFile(filepath.Join(dir, "samples")); e != nil || string(b) != "\x00\x01\x02\x03" {
		t.Fatal("last samples not drained", e)
	}
	cmd, ctx, cancel := shell("echo ready >&2; printf '\\001\\002\\003\\004'; exec /bin/sleep 20")
	f, closeSpeaker, e := stream(cmd, name, cancel, false)
	if e != nil {
		t.Fatal("start speaker", e)
	}
	defer closeSpeaker()
	var buf [4]byte
	if _, e := io.ReadFull(f, buf[:]); e != nil || buf != [4]byte{1, 2, 3, 4} {
		t.Fatal("speaker PCM", e)
	}
	cancel()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("cancellation")
	}
	closeSpeaker()
	cmd, _, cancel = shell("echo driver_inactive >&2;exit 1")
	if _, _, e := stream(cmd, name, cancel, false); e != problem("driver_inactive") {
		t.Fatal("early failure", e)
	}
	cmd, ctx, cancel = shell("echo ready >&2;exit 1")
	_, end, e := stream(cmd, name, cancel, true)
	if e != nil {
		t.Fatal(e)
	}
	defer end()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("unobserved adapter exit")
	}
}

// covers: MEDIA-HAL-002
func TestHALBundleLocations(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keg := filepath.Join(dir, "package")
	bin := filepath.Join(keg, "bin")
	exe := filepath.Join(bin, "nemo")
	link := filepath.Join(dir, "nemo")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(bin, BundleName)
	brew := filepath.Join(keg, "libexec", BundleName)
	if bundledPath(link) != next {
		t.Fatal("missing default path")
	}
	for _, want := range []string{brew, next} {
		if err := os.MkdirAll(want, 0700); err != nil {
			t.Fatal(err)
		}
		if bundledPath(link) != want || bundledPath(exe) != want {
			t.Fatal("wrong packaged location")
		}
	}
	if got, err := sourcePath("explicit"); err != nil || got != "explicit" {
		t.Fatal("ignored explicit path")
	}
}
