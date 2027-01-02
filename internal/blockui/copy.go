// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// CopyExclusive stages a local drop next to its target. It never follows
// links in a transferred tree or replaces an existing entry.
func CopyExclusive(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return os.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	root, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	destDir, err := filepath.EvalSymlinks(filepath.Dir(dst))
	if err != nil {
		return err
	}
	if strings.HasPrefix(destDir+"/", root+"/") {
		return fmt.Errorf("cannot copy a folder inside itself")
	}
	stage, err := os.MkdirTemp(destDir, ".nemo-drop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	out := filepath.Join(stage, "data")
	n := 0
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		n++
		if n > maxEntries {
			return fmt.Errorf("too many entries")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		target := filepath.Join(out, rel)
		if d.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("cannot copy %s", path)
		}
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("not a file")
		}
		g, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = io.CopyN(g, f, st.Size())
		closed := g.Close()
		if err != nil {
			return err
		}
		return closed
	}); err != nil {
		return err
	}
	return renameExclusive(out, dst)
}

// PublishDrop moves a staged entry into place without replacing an
// existing file, even if a concurrent transfer chose the same name.
func PublishDrop(src, dir, name string, folder bool) (string, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", fmt.Errorf("expected a file name")
	}
	ext := filepath.Ext(name)
	if folder || name == ext {
		ext = ""
	}
	for n := 1; n <= 10000; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s %d%s", strings.TrimSuffix(name, ext), n, ext)
		}
		dst := filepath.Join(dir, candidate)
		err := renameExclusive(src, dst)
		if err == nil {
			return dst, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("cannot find a free file name")
}
