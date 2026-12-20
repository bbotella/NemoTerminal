// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PluginAPI is the revision of the plugin APIs this nemo offers, server
// and client alike (TUI-PLUG-001). A plugin whose manifest asks for a
// newer one is refused.
const PluginAPI = 1

// PluginManifestFile is the manifest's name in a plugin's directory; the
// server part is PluginServerFile and the client part PluginClientFile.
const (
	PluginManifestFile = "plugin.json"
	PluginServerFile   = "server.lua"
	PluginClientFile   = "client.lua"
	PluginLockFile     = "plugins.lock"
)

// PluginManifest is plugin.json: what a plugin is (TUI-PLUG-001).
type PluginManifest struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	// Kind: "server", "client" or "both".
	Kind     string `json:"kind"`
	API      int    `json:"api"`
	Homepage string `json:"homepage,omitempty"`
}

// Server reports whether the plugin has a server part.
func (m PluginManifest) Server() bool { return m.Kind == "server" || m.Kind == "both" }

// Client reports whether the plugin has a client part.
func (m PluginManifest) Client() bool { return m.Kind == "client" || m.Kind == "both" }

// Names a plugin may not take: they begin action names that are not a
// plugin's.
var reservedPluginNames = map[string]bool{
	"ui": true, "rex": true, "nemo": true, "com": true, "client": true, "server": true, "session": true,
	"block": true, "window": true, "plugin": true, "plugins": true, "help": true, "config": true,
}

// PluginNameError says what is wrong with a plugin name, or is nil.
func PluginNameError(name string) error {
	switch {
	case name == "":
		return errors.New("a plugin needs a name")
	case len(name) > 40:
		return fmt.Errorf("plugin name %q is longer than 40 characters", name)
	case name[0] < 'a' || name[0] > 'z':
		return fmt.Errorf("plugin name %q must start with a letter a-z", name)
	case reservedPluginNames[name]:
		return fmt.Errorf("plugin name %q is taken by nemo", name)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return fmt.Errorf("plugin name %q has a character outside a-z, 0-9 and \"_\"", name)
		}
	}
	return nil
}

// ParsePluginManifest reads and checks a manifest.
func ParsePluginManifest(b []byte) (PluginManifest, error) {
	var m PluginManifest
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %v", PluginManifestFile, err)
	}
	if err := PluginNameError(m.Name); err != nil {
		return m, fmt.Errorf("%s: %v", PluginManifestFile, err)
	}
	switch {
	case m.Version == "":
		return m, fmt.Errorf("%s: version is required", PluginManifestFile)
	case m.Kind != "server" && m.Kind != "client" && m.Kind != "both":
		return m, fmt.Errorf("%s: kind must be server, client or both, not %q", PluginManifestFile, m.Kind)
	case m.API < 1:
		return m, fmt.Errorf("%s: api, the plugin API revision it needs, must be 1 or more", PluginManifestFile)
	}
	return m, nil
}

// ReadPluginManifest reads dir's manifest and checks that its name is the
// directory's and that its parts are there.
func ReadPluginManifest(dir string) (PluginManifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, PluginManifestFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return PluginManifest{}, fmt.Errorf("it has no %s", PluginManifestFile)
		}
		return PluginManifest{}, err
	}
	m, err := ParsePluginManifest(b)
	if err != nil {
		return m, err
	}
	if base := filepath.Base(dir); base != m.Name {
		return m, fmt.Errorf("%s names it %q, but its directory is %q", PluginManifestFile, m.Name, base)
	}
	for _, part := range []struct {
		has  bool
		file string
	}{{m.Server(), PluginServerFile}, {m.Client(), PluginClientFile}} {
		if !part.has {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, part.file)); err != nil {
			return m, fmt.Errorf("it is a %s plugin but has no %s", m.Kind, part.file)
		}
	}
	return m, nil
}

// PluginLock is plugins.lock, next to the plugins: what was installed
// from where, pinned, and which plugins are turned off (TUI-PLUG-005).
type PluginLock struct {
	Version int                   `json:"version"`
	Plugins map[string]*LockEntry `json:"plugins"`
}

// LockEntry is one plugin in the lock file. A plugin placed by hand has
// an entry only once it is disabled.
type LockEntry struct {
	// Source is the git URL or tarball URL it came from, Ref the tag,
	// branch or commit asked for.
	Source string `json:"source,omitempty"`
	Ref    string `json:"ref,omitempty"`
	// Commit is the exact commit of a git source; SHA256 the checksum of
	// a tarball as downloaded.
	Commit string `json:"commit,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// Tree is the checksum of the installed files (PluginTreeHash): files
	// that no longer match it are refused.
	Tree     string `json:"tree,omitempty"`
	Version  string `json:"version,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// ReadPluginLock reads dir/plugins.lock; a missing file is an empty lock.
func ReadPluginLock(dir string) (PluginLock, error) {
	l := PluginLock{Version: 1, Plugins: map[string]*LockEntry{}}
	b, err := os.ReadFile(filepath.Join(dir, PluginLockFile))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("%s: %v", filepath.Join(dir, PluginLockFile), err)
	}
	if l.Plugins == nil {
		l.Plugins = map[string]*LockEntry{}
	}
	return l, nil
}

// WritePluginLock writes dir/plugins.lock in one step.
func WritePluginLock(dir string, l PluginLock) error {
	l.Version = 1
	for name, e := range l.Plugins {
		if *e == (LockEntry{}) {
			delete(l.Plugins, name) // nothing left to record
		}
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".plugins.lock-*")
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, PluginLockFile))
}

// PluginTreeHash is the checksum of a plugin's files: their paths, modes
// and bytes, .git left out. A symbolic link is refused, so that a plugin
// cannot reach outside its directory.
func PluginTreeHash(dir string) (string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 {
			rel, _ := filepath.Rel(dir, p)
			return fmt.Errorf("%s is a symbolic link, which plugins may not have", rel)
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, p := range files {
		rel, _ := filepath.Rel(dir, p)
		st, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		exec := "0"
		if st.Mode()&0o111 != 0 {
			exec = "1"
		}
		fmt.Fprintf(h, "%s\x00%s\x00%d\x00", filepath.ToSlash(rel), exec, st.Size())
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FoundPlugin is a plugin directory as DiscoverPlugins found it.
type FoundPlugin struct {
	Dir      string
	Manifest PluginManifest
	Lock     *LockEntry // nil when the lock file does not name it
	// Err is why it cannot be used: a bad manifest, an API this nemo
	// lacks, files that no longer match the pin.
	Err error
}

// Disabled reports whether the lock file turns the plugin off.
func (f FoundPlugin) Disabled() bool { return f.Lock != nil && f.Lock.Disabled }

// Name is the plugin's name: its manifest's, else its directory's.
func (f FoundPlugin) Name() string {
	if f.Manifest.Name != "" {
		return f.Manifest.Name
	}
	return filepath.Base(f.Dir)
}

// DiscoverPlugins lists the plugins under dir (the plugins directory of
// a configuration directory), sorted by name, and reads the lock file.
// A missing dir has none.
func DiscoverPlugins(dir string) ([]FoundPlugin, PluginLock, error) {
	lock, lerr := ReadPluginLock(dir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, lock, lerr
	}
	if err != nil {
		return nil, lock, err
	}
	var out []FoundPlugin
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		f := FoundPlugin{Dir: filepath.Join(dir, e.Name()), Lock: lock.Plugins[e.Name()]}
		f.Manifest, f.Err = ReadPluginManifest(f.Dir)
		if f.Err == nil && f.Manifest.API > PluginAPI {
			f.Err = fmt.Errorf("it needs plugin API %d, and this nemo has %d: update nemo", f.Manifest.API, PluginAPI)
		}
		if f.Err == nil {
			// The checksum also refuses symbolic links, pinned or not.
			sum, err := PluginTreeHash(f.Dir)
			switch {
			case err != nil:
				f.Err = err
			case f.Lock != nil && f.Lock.Tree != "" && sum != f.Lock.Tree:
				f.Err = fmt.Errorf("its files no longer match what %s pinned; run nemo plugin update %s, or install it again", PluginLockFile, f.Name())
			}
		}
		out = append(out, f)
	}
	return out, lock, lerr
}
