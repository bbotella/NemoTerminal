// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package coreaudio validates the optional HAL plug-in and mediates the
// server's access to its virtual devices. No hardware is opened here.
package coreaudio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	HALDir     = "/Library/Audio/Plug-Ins/HAL"
	BundleName = "NemoAudio.driver"
	Driver     = "Contents/MacOS/NemoAudio"
	Bridge     = "Contents/Helpers/nemo-audio"
	maxFile    = 8 << 20
)

// BundleHash is set by the package builder after signing both executables.
// An ad hoc signature alone does not establish who built the driver.
var BundleHash string
var entries = [...]string{"Contents/Info.plist", Driver, Bridge, "Contents/_CodeSignature/CodeResources"}

type bundle struct {
	digest string
	data   map[string][]byte
}

func trusted(info fs.FileInfo, owner int) bool {
	if owner < 0 {
		return true
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(s.Uid) == owner && info.Mode().Perm()&0022 == 0
}

func inspect(path string, owner int) (bundle, error) {
	var b bundle
	st, err := os.Lstat(path)
	if err != nil {
		return b, err
	}
	if !st.IsDir() || !trusted(st, owner) {
		return b, errors.New("invalid or untrusted audio bundle")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return b, err
	}
	defer root.Close()
	b.data = make(map[string][]byte)
	// Enumerate the exact payload, without following a symlink inside it.
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !trusted(info, owner) {
			return errors.New("untrusted audio bundle member")
		}
		if info.IsDir() {
			if name == "." {
				return nil
			}
			for _, file := range entries {
				if strings.HasPrefix(file, name+"/") {
					return nil
				}
			}
			return errors.New("unexpected audio bundle directory")
		}
		for _, file := range entries {
			if name != file {
				continue
			}
			if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxFile {
				return errors.New("invalid audio bundle member")
			}
			if owner >= 0 && (name == Bridge || name == Driver) && info.Mode().Perm()&0111 != 0111 {
				return errors.New("audio executable is not runnable")
			}
			f, e := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
			if e != nil {
				return e
			}
			defer f.Close()
			st, e := f.Stat()
			if e != nil || !os.SameFile(info, st) {
				return errors.New("audio bundle changed while reading")
			}
			data, e := io.ReadAll(io.LimitReader(f, maxFile+1))
			if e != nil || int64(len(data)) != info.Size() {
				return errors.New("incomplete audio bundle member")
			}
			b.data[name] = data
			return nil
		}
		return errors.New("unexpected audio bundle member")
	})
	if err != nil {
		return b, err
	}
	h := sha256.New()
	for _, file := range entries {
		data := b.data[file]
		if len(data) == 0 {
			return b, errors.New("incomplete audio bundle")
		}
		fmt.Fprintf(h, "%s %x\n", file, sha256.Sum256(data))
	}
	b.digest = hex.EncodeToString(h.Sum(nil))
	return b, nil
}

func signature(ctx context.Context, path string) error {
	for _, check := range []struct{ name, id string }{{path, "org.nemoterminal.audio"}, {filepath.Join(path, Bridge), "org.nemoterminal.audio.bridge"}} {
		cmd := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "--deep", `-R=identifier "`+check.id+`"`, check.name)
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		if cmd.Run() != nil {
			return fmt.Errorf("invalid signature or identity for %s", check.id)
		}
	}
	return nil
}

// Digest is used by tools/audiopack to bind the CLI to one verified payload.
func Digest(ctx context.Context, path string) (string, error) {
	b, err := inspect(path, -1)
	if err != nil {
		return "", err
	}
	if err = signature(ctx, path); err != nil {
		return "", err
	}
	return b.digest, nil
}

func stageBundle(ctx context.Context, path string, b bundle, owner int) error {
	for _, file := range entries {
		name := filepath.Join(path, file)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		mode := fs.FileMode(0644)
		if file == Driver || file == Bridge {
			mode = 0755
		}
		if err := os.WriteFile(name, b.data[file], mode); err != nil {
			return err
		}
	}
	// Ensure the system audio process can traverse the bundle even if
	// the installing administrator has a private umask.
	if err := filepath.WalkDir(path, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || p == filepath.Join(path, Driver) || p == filepath.Join(path, Bridge) {
			return os.Chmod(p, 0755)
		}
		return os.Chmod(p, 0644)
	}); err != nil {
		return err
	}
	copy, err := inspect(path, owner)
	if err != nil {
		return err
	}
	if copy.digest != b.digest {
		return errors.New("staged audio bundle differs from its source")
	}
	return signature(ctx, path)
}

func installAt(ctx context.Context, src, dir, expected string, owner int) (bool, error) {
	if expected == "" {
		return false, errors.New("use a macOS package built with tools/release/build.sh to install the driver")
	}
	next, err := inspect(src, -1)
	if err != nil {
		return false, err
	}
	if next.digest != expected {
		return false, errors.New("audio bundle does not match this Nemo build")
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || !trusted(st, owner) {
		return false, errors.New("untrusted or missing HAL directory")
	}
	dst := filepath.Join(dir, BundleName)
	exists := false
	if _, e := os.Lstat(dst); e == nil {
		exists = true
		prev, e := inspect(dst, owner)
		if e != nil {
			return false, e
		}
		if e = signature(ctx, dst); e != nil {
			return false, e
		}
		if prev.digest == next.digest {
			return false, nil
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return false, e
	}
	// Only stage the pinned bytes. None of the input's file ownership,
	// extended attributes, links or modes are copied as an administrator.
	tmp, err := os.MkdirTemp(dir, ".nemo-install-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, BundleName)
	if err = stageBundle(ctx, stage, next, owner); err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	mode := uint32(unix.RENAME_EXCL)
	if exists {
		mode = unix.RENAME_SWAP
	}
	if err = unix.RenameatxNp(unix.AT_FDCWD, stage, unix.AT_FDCWD, dst, mode); err != nil {
		return false, err
	}
	return true, nil
}

func sourcePath(src string) (string, error) {
	if src != "" {
		return src, nil
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	return bundledPath(exe), nil
}

// An unpacked archive keeps the bundle alongside the program. Homebrew
// links the program into bin and stores the bundle under its own keg.
func bundledPath(exe string) string {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	next := filepath.Join(dir, BundleName)
	if _, err := os.Lstat(next); errors.Is(err, os.ErrNotExist) && filepath.Base(dir) == "bin" {
		libexec := filepath.Join(filepath.Dir(dir), "libexec", BundleName)
		if _, err := os.Lstat(libexec); err == nil {
			return libexec
		}
	}
	return next
}

func Check(ctx context.Context, src string) error {
	path, err := sourcePath(src)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	digest, err := Digest(ctx, path)
	if err != nil {
		return err
	}
	if digest != BundleHash {
		return errors.New("audio bundle does not match this Nemo build")
	}
	return nil
}

func Install(ctx context.Context, src string, restart bool) (bool, error) {
	if os.Geteuid() != 0 {
		return false, errors.New("run sudo nemo microphone install locally to install the virtual devices")
	}
	src, err := sourcePath(src)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	changed, err := installAt(ctx, src, HALDir, BundleHash, 0)
	if changed && restart {
		// Only an explicit, successful, non-idempotent installation reaches here.
		cmd := exec.CommandContext(ctx, "/usr/bin/killall", "-TERM", "coreaudiod")
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		if cmd.Run() != nil {
			return true, errors.New("driver installed. Reload Core Audio before using it")
		}
	}
	return changed, err
}
