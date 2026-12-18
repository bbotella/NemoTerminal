// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command licenses writes the third-party licences file that release
// archives carry (spec/architecture/libghostty-vt.md, step 6): the full
// licence text of every component compiled into nemo, and fails when a
// component has no licence file or one that constitution §5.3 does not
// allow.
//
//	go run ./tools/licenses [-tags ghostty -ghostty-cache DIR] [-o FILE]
//
// Go modules are those `go list -deps` finds for ./cmd/nemo on darwin and
// linux, plus the packages vendored under third_party/. With the ghostty
// tag, libghostty-vt and the code built into it are read from the cache
// tools/ghostty/build-libghostty-vt.sh fills. Without -o it only checks.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// component is one body of third-party code compiled into nemo.
type component struct {
	Name, Version, Dir string
	// Extra holds licence files the component's package leaves out
	// (tools/licenses/extra).
	Extra string
	Files []licenseFile
}

type licenseFile struct {
	Name, Text string
	Kinds      []string // the licences recognised in it
}

// allowed are the licences constitution §5.3 allows.
var allowed = map[string]bool{"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "Apache-2.0": true, "ISC": true, "Unicode-3.0": true}

var licenseName = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents)([-_.].*)?$`)

func main() {
	tags := flag.String("tags", "", "build tags of the release build")
	cache := flag.String("ghostty-cache", defaultCache(), "libghostty-vt build cache (with -tags ghostty)")
	out := flag.String("o", "", "write the licences file here (default: only check)")
	flag.Parse()
	comps, err := collect(*tags, *cache)
	if err == nil {
		err = check(comps)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
	if *out == "" {
		for _, c := range comps {
			fmt.Printf("%-60s %s\n", c.Name, strings.Join(kinds(c), ", "))
		}
		return
	}
	var b bytes.Buffer
	render(&b, comps)
	if err := os.WriteFile(*out, b.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
}

// defaultCache is the cache tools/ghostty/build-libghostty-vt.sh uses.
func defaultCache() string {
	if c := os.Getenv("NEMO_GHOSTTY_CACHE"); c != "" {
		return c
	}
	if x := os.Getenv("XDG_CACHE_HOME"); x != "" {
		return filepath.Join(x, "nemo", "ghostty")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "nemo", "ghostty")
}

func collect(tags, cache string) ([]component, error) {
	comps := map[string]component{}
	for _, goos := range []string{"darwin", "linux"} {
		mods, err := goModules(tags, goos)
		if err != nil {
			return nil, err
		}
		for _, m := range mods {
			comps[m.Name] = m
		}
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, fmt.Errorf("go env GOROOT: %w", err)
	}
	goversion, _ := exec.Command("go", "env", "GOVERSION").Output()
	// Some installations (Homebrew) keep Go's LICENSE one level above
	// GOROOT, and its PATENTS in GOROOT.
	godir := strings.TrimSpace(string(goroot))
	gocomp := component{Name: "Go standard library and runtime", Version: strings.TrimSpace(string(goversion)), Dir: godir}
	if !exists(filepath.Join(godir, "LICENSE")) && exists(filepath.Join(godir, "..", "LICENSE")) {
		gocomp.Dir, gocomp.Extra = filepath.Dir(godir), godir
	}
	comps["go"] = gocomp
	vendored, err := filepath.Glob("third_party/*")
	if err != nil {
		return nil, err
	}
	for _, dir := range vendored {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			comps[dir] = component{Name: dir + " (vendored)", Dir: dir}
		}
	}
	if slices.Contains(strings.Split(tags, ","), "ghostty") {
		gh, err := ghosttyComponents(cache)
		if err != nil {
			return nil, err
		}
		for _, c := range gh {
			comps[c.Name] = c
		}
	}
	var list []component
	for _, c := range comps {
		files, err := licenseFiles(c.Dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.Name, err)
		}
		c.Files = files
		if c.Extra != "" {
			extra, err := licenseFiles(c.Extra)
			if err != nil {
				return nil, fmt.Errorf("%s: extra licences: %w", c.Name, err)
			}
			c.Files = append(c.Files, extra...)
		}
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, nil
}

// goModules lists the modules ./cmd/nemo links on goos.
func goModules(tags, goos string) ([]component, error) {
	cmd := exec.Command("go", "list", "-deps", "-tags", tags, "-json=Module,Standard", "./cmd/nemo")
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOFLAGS=-mod=readonly")
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list (GOOS=%s): %w", goos, err)
	}
	var out []component
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var p struct {
			Standard bool
			Module   *struct {
				Path, Version, Dir string
				Main               bool
			}
		}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		if p.Module.Dir == "" {
			return nil, fmt.Errorf("module %s is not downloaded (run go mod download)", p.Module.Path)
		}
		out = append(out, component{Name: p.Module.Path, Version: p.Module.Version, Dir: p.Module.Dir})
	}
	return out, nil
}

// ghosttyComponents are libghostty-vt and the code built into it, found in
// the build cache by the release the build script pins.
func ghosttyComponents(cache string) ([]component, error) {
	const vt = "1.1.0"
	src := filepath.Join(cache, "libghostty-vt-"+vt)
	deps := filepath.Join(cache, "libghostty-vt-"+vt+"-deps")
	entries, err := os.ReadDir(deps)
	if err != nil {
		return nil, fmt.Errorf("libghostty-vt dependencies: %w (run make ghostty first)", err)
	}
	found := map[string]string{}
	for _, e := range entries {
		dir := filepath.Join(deps, e.Name())
		switch {
		case strings.HasPrefix(e.Name(), "translate_c-"):
			found["translate-c"] = dir
		case strings.HasPrefix(e.Name(), "aro-"):
			found["aro"] = dir
		case strings.HasPrefix(e.Name(), "uucode-"):
			found["uucode"] = dir
		case exists(filepath.Join(dir, "hwy")):
			found["highway"] = dir
		case exists(filepath.Join(dir, "release")) && exists(filepath.Join(dir, "sync.txt")):
			found["wuffs"] = dir
		}
	}
	found["simdutf"] = filepath.Join(src, "pkg", "simdutf", "vendor")
	out := []component{{Name: "libghostty-vt", Version: vt, Dir: src}}
	for _, name := range []string{"aro", "highway", "simdutf", "translate-c", "uucode", "wuffs"} {
		dir, ok := found[name]
		if !ok || !exists(dir) {
			return nil, fmt.Errorf("libghostty-vt dependency %s not found in %s", name, deps)
		}
		c := component{Name: "libghostty-vt: " + name, Dir: dir}
		if extra := filepath.Join("tools", "licenses", "extra", name); exists(extra) {
			c.Extra = extra
		}
		out = append(out, c)
	}
	return out, nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// licenseFiles reads the licence and notice files at the top of dir and
// in its licenses/ directory, where some projects keep additional terms.
func licenseFiles(dir string) ([]licenseFile, error) {
	var out []licenseFile
	for _, sub := range []string{"", "licenses", "LICENSES"} {
		d := filepath.Join(dir, sub)
		entries, err := os.ReadDir(d)
		if err != nil {
			if sub != "" {
				continue
			}
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || (sub == "" && !licenseName.MatchString(e.Name())) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(d, e.Name()))
			if err != nil {
				return nil, err
			}
			text := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
			out = append(out, licenseFile{Name: filepath.Join(sub, e.Name()), Text: text, Kinds: classify(text)})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no licence file")
	}
	return out, nil
}

// classify names the licences whose text appears in a file.
func classify(t string) []string {
	n := strings.Join(strings.Fields(strings.ToLower(t)), " ")
	var k []string
	has := func(s string) bool { return strings.Contains(n, s) }
	if has("apache license") && has("version 2.0") {
		k = append(k, "Apache-2.0")
	}
	if has("permission is hereby granted, free of charge") {
		k = append(k, "MIT")
	}
	if has("redistribution and use in source and binary forms") {
		if has("neither the name") || has("names of its contributors") {
			k = append(k, "BSD-3-Clause")
		} else {
			k = append(k, "BSD-2-Clause")
		}
	}
	if has("permission to use, copy, modify, and/or distribute this software") || has("permission to use, copy, modify, and distribute this software for any purpose with or without fee") {
		k = append(k, "ISC")
	}
	if has("unicode license v3") || has("unicode, inc. license agreement") {
		k = append(k, "Unicode-3.0")
	}
	return k
}

// check fails on a component without a recognised, allowed licence. A file
// with no licence text of its own (a NOTICE, or a pointer to the files that
// carry it) is fine when another file of the component has one.
func check(comps []component) error {
	var errs []error
	for _, c := range comps {
		ks := kinds(c)
		if len(ks) == 0 {
			errs = append(errs, fmt.Errorf("%s: no licence recognised in %s", c.Name, fileNames(c)))
		}
		for _, k := range ks {
			if !allowed[k] {
				errs = append(errs, fmt.Errorf("%s: licence %s is not allowed (constitution §5.3)", c.Name, k))
			}
		}
	}
	return errors.Join(errs...)
}

func kinds(c component) []string {
	var ks []string
	for _, f := range c.Files {
		for _, k := range f.Kinds {
			if !slices.Contains(ks, k) {
				ks = append(ks, k)
			}
		}
	}
	sort.Strings(ks)
	return ks
}

func fileNames(c component) string {
	var n []string
	for _, f := range c.Files {
		n = append(n, f.Name)
	}
	return strings.Join(n, ", ")
}

func render(w io.Writer, comps []component) {
	fmt.Fprintf(w, "Third-party software in nemo\n\n")
	fmt.Fprintf(w, "nemo is licensed under the Apache License, Version 2.0 (see LICENSE and NOTICE).\n")
	fmt.Fprintf(w, "This binary also contains the following software, under the licences below.\n\n")
	for _, c := range comps {
		v := ""
		if c.Version != "" {
			v = " " + c.Version
		}
		fmt.Fprintf(w, "  %s%s (%s)\n", c.Name, v, strings.Join(kinds(c), ", "))
	}
	for _, c := range comps {
		fmt.Fprintf(w, "\n%s\n%s\n", strings.Repeat("=", 78), c.Name)
		if c.Version != "" {
			fmt.Fprintf(w, "Version: %s\n", c.Version)
		}
		fmt.Fprintf(w, "Licence: %s\n", strings.Join(kinds(c), ", "))
		for _, f := range c.Files {
			fmt.Fprintf(w, "\n--- %s ---\n\n%s\n", f.Name, f.Text)
		}
	}
}
