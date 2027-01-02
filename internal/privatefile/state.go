// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package privatefile stores the personal server's network state. The
// on-disk files are internal implementation data, never API responses.
package privatefile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bbotella/NemoTerminal/internal/osutil"
)

const limit = 2 << 20

func Dir(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("private state requires an absolute directory")
	}
	if err := makePrivateDir(path); err != nil {
		return err
	}
	return check(path, true)
}

func check(path string, dir bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if dir != st.IsDir() || !dir && !st.Mode().IsRegular() || !trusted(path, st) {
		return fmt.Errorf("unsafe private network state")
	}
	return nil
}

func Read(path string, v any) error {
	if err := check(filepath.Dir(path), true); err != nil {
		return err
	}
	if err := check(path, false); err != nil {
		return err
	}
	f, err := osutil.OpenNoFollow(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || !trusted(path, st) {
		return errors.New("invalid network state file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	defer clear(b)
	if len(b) > limit || json.Unmarshal(b, v) != nil {
		return errors.New("invalid private network state")
	}
	return nil
}

func Write(path string, v any) error {
	dir := filepath.Dir(path)
	if err := Dir(dir); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	defer clear(b)
	if len(b) > limit {
		return errors.New("network state too large")
	}
	f, err := os.CreateTemp(dir, ".network-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = check(f.Name(), false); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
