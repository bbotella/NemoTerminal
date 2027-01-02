// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command rexschema extracts the structure of the reference Rex control API.
//
// It runs `rex api list --json` against an isolated Rex server, keeps the raw
// reply under research/ (local only: it contains Superlogical's prose), and
// writes spec/api/ files that hold only interface facts: method names, field
// names, types, enums, required lists and limits. Descriptions, examples and
// validation notes are removed (constitution §4).
//
// Before contacting the server it refuses the user's real server sockets and
// checks that the `rex` on PATH is the pinned reference version
// (testdata/rex/VERSION), as validation.md §1 requires.
//
//	rexschema -server /tmp/t/rex.sock -spec spec/api -raw research/api-raw
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/difftest"
)

// proseKeys are removed wherever they appear in a schema.
var proseKeys = map[string]bool{
	"description": true, "title": true, "examples": true, "example": true,
	"$comment": true,
}

func main() {
	server := flag.String("server", "", "socket of an isolated reference Rex server (required)")
	specDir := flag.String("spec", "spec/api", "output directory for stripped schemas")
	rawDir := flag.String("raw", "research/api-raw", "output directory for the raw reply (git-ignored)")
	versionFile := flag.String("version-file", "testdata/rex/VERSION", "pinned reference version")
	flag.Parse()
	if *server == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := difftest.CheckIsolated(*server); err != nil {
		log.Fatal(err)
	}
	pinned, err := firstLine(*versionFile)
	if err != nil {
		log.Fatalf("reading the pinned version: %v", err)
	}
	if err := checkVersion(pinned, rexVersion); err != nil {
		log.Fatal(err)
	}
	cmd := exec.Command("rex", "-S", *server, "--autostart=false", "api", "list", "--json")
	cmd.Env = difftest.CleanEnv(os.Environ())
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		log.Fatalf("rex api list: %v", err)
	}
	must(os.MkdirAll(*rawDir, 0o755))
	must(os.WriteFile(filepath.Join(*rawDir, "api-list.json"), raw, 0o644))

	var list struct {
		HTTP       map[string]string `json:"http"`
		Methods    []map[string]any  `json:"methods"`
		BlockTypes []struct {
			Creator string           `json:"creator"`
			Flavors []string         `json:"flavors"`
			Methods []map[string]any `json:"methods"`
			Events  map[string]any   `json:"events"`
		} `json:"block_types"`
	}
	must(json.Unmarshal(raw, &list))

	// Only the generated parts are replaced; hand-written files in specDir
	// (embed.go, scope annotations) are kept.
	for _, sub := range []string{"methods", "blocks", "index.json", "session_help.json"} {
		must(os.RemoveAll(filepath.Join(*specDir, sub)))
	}
	index := map[string]any{"http": list.HTTP}
	var names []string
	for _, m := range list.Methods {
		name, _ := m["name"].(string)
		names = append(names, name)
		write(filepath.Join(*specDir, "methods", name+".json"), method(m))
	}
	sort.Strings(names)
	index["methods"] = names
	var blocks []map[string]any
	for _, bt := range list.BlockTypes {
		var bnames []string
		for _, m := range bt.Methods {
			name, _ := m["name"].(string)
			bnames = append(bnames, name)
			write(filepath.Join(*specDir, "blocks", bt.Creator, name+".json"), method(m))
		}
		if bt.Events != nil {
			write(filepath.Join(*specDir, "blocks", bt.Creator, "_events.json"), strip(bt.Events))
		}
		sort.Strings(bnames)
		blocks = append(blocks, map[string]any{"creator": bt.Creator, "flavors": bt.Flavors, "methods": bnames})
	}
	// api list carries no block events; a terminal's describe_block does.
	if ev, err := terminalEvents(*server); err != nil {
		log.Printf("terminal events not recorded: %v", err)
	} else {
		write(filepath.Join(*specDir, "blocks", "com.superlogical.terminal", "_events.json"), strip(ev))
	}
	// block_creator.list adds each flavor's options and the events of the
	// creators other than the terminal (whose come from describe_block).
	if cs, err := creators(*server, *rawDir); err != nil {
		log.Printf("block creators not recorded: %v", err)
	} else {
		for _, c := range cs {
			var fl []any
			for _, f := range c.Flavors {
				fl = append(fl, strip(f))
			}
			write(filepath.Join(*specDir, "blocks", c.Name, "_flavors.json"), fl)
			if len(c.API.Keys) > 0 {
				write(filepath.Join(*specDir, "blocks", c.Name, "_keys.json"), strip(c.API.Keys))
			}
			if c.Name != "com.superlogical.terminal" && len(c.API.Events) > 0 {
				write(filepath.Join(*specDir, "blocks", c.Name, "_events.json"), strip(c.API.Events))
			}
		}
	}
	// session.help is a session's own view of the API: fewer methods, in
	// its own order, with some schemas that differ from api list's.
	if sh, err := sessionHelp(*server); err != nil {
		log.Printf("session.help not recorded: %v", err)
	} else {
		write(filepath.Join(*specDir, "session_help.json"), sh)
	}
	index["block_types"] = blocks
	write(filepath.Join(*specDir, "index.json"), index)
	fmt.Printf("wrote %d methods and %d block types to %s\n", len(names), len(blocks), *specDir)
}

// sessionHelp creates a scratch session on the isolated server and records
// the interface facts of its session.help reply: the http paths and, in
// order, each method's stripped schemas. Block types are left out: they
// are the ones api list gives.
func sessionHelp(server string) (map[string]any, error) {
	rex := func(args ...string) ([]byte, error) {
		cmd := exec.Command("rex", append([]string{"-S", server, "--autostart=false"}, args...)...)
		cmd.Env = difftest.CleanEnv(os.Environ())
		cmd.Stderr = os.Stderr
		return cmd.Output()
	}
	out, err := rex("new", "rexschema-help", "--json")
	if err != nil {
		return nil, err
	}
	defer rex("kill", "rexschema-help")
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(out, &created); err != nil || created.SessionID == "" {
		return nil, fmt.Errorf("unexpected reply to new: %s", out)
	}
	args, _ := json.Marshal(map[string]string{"session_id": created.SessionID})
	out, err = rex("api", "call", "session.help", string(args))
	if err != nil {
		return nil, err
	}
	var help struct {
		HTTP    map[string]string `json:"http"`
		Methods []map[string]any  `json:"methods"`
	}
	if err := json.Unmarshal(out, &help); err != nil || len(help.Methods) == 0 {
		return nil, fmt.Errorf("unexpected reply to session.help")
	}
	var methods []any
	for _, m := range help.Methods {
		methods = append(methods, method(m))
	}
	return map[string]any{"http": help.HTTP, "methods": methods}, nil
}

// creatorEntry holds the public capabilities published by block_creator.list.
type creatorEntry struct {
	Name    string           `json:"name"`
	Flavors []map[string]any `json:"flavors"`
	API     struct {
		Keys   []any          `json:"keys"`
		Events map[string]any `json:"events"`
	} `json:"api"`
}

// creators asks block_creator.list, keeping the raw reply under rawDir.
func creators(server, rawDir string) ([]creatorEntry, error) {
	cmd := exec.Command("rex", "-S", server, "--autostart=false", "api", "call", "block_creator.list")
	cmd.Env = difftest.CleanEnv(os.Environ())
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	must(os.WriteFile(filepath.Join(rawDir, "block-creators.json"), raw, 0o644))
	var out struct {
		Creators []creatorEntry `json:"creators"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Creators) == 0 {
		return nil, fmt.Errorf("unexpected reply to block_creator.list: %.200s", raw)
	}
	return out.Creators, nil
}

// terminalEvents reads the terminal event schemas from a temporary block
// and destroys its session on the isolated server.
func terminalEvents(server string) (map[string]any, error) {
	rex := func(args ...string) ([]byte, error) {
		cmd := exec.Command("rex", append([]string{"-S", server, "--autostart=false"}, args...)...)
		cmd.Env = difftest.CleanEnv(os.Environ())
		cmd.Stderr = os.Stderr
		return cmd.Output()
	}
	out, err := rex("new", "rexschema-scratch", "--json")
	if err != nil {
		return nil, err
	}
	defer rex("kill", "rexschema-scratch")
	var created struct {
		Windows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(out, &created); err != nil || len(created.Windows) == 0 || len(created.Windows[0].BlockIDs) == 0 {
		return nil, fmt.Errorf("unexpected reply to new: %s", out)
	}
	out, err = rex("block", "inspect", created.Windows[0].BlockIDs[0], "-s", "rexschema-scratch", "--json")
	if err != nil {
		return nil, err
	}
	var insp struct {
		API struct {
			Events map[string]any `json:"events"`
		} `json:"api"`
	}
	if err := json.Unmarshal(out, &insp); err != nil || len(insp.API.Events) == 0 {
		return nil, fmt.Errorf("no events in block inspect")
	}
	return insp.API.Events, nil
}

// rexVersion returns the output of the local rex binary's version command.
// Only `rex --version` and `rex version` are run; neither contacts a server.
func rexVersion() (string, error) {
	var errs []error
	for _, args := range [][]string{{"--version"}, {"version"}} {
		cmd := exec.Command("rex", args...)
		cmd.Env = difftest.CleanEnv(os.Environ())
		out, err := cmd.Output()
		if err == nil && len(bytes.TrimSpace(out)) > 0 {
			return string(out), nil
		}
		errs = append(errs, fmt.Errorf("rex %s: %v", args[0], err))
	}
	return "", errors.Join(errs...)
}

// checkVersion compares the first line of the reference binary's version
// output with the pinned one and refuses on any difference: a different Rex
// needs a deliberate re-baseline, not a silent one (validation.md §1).
func checkVersion(pinned string, version func() (string, error)) error {
	out, err := version()
	if err != nil {
		return fmt.Errorf("cannot determine the rex version: %w", err)
	}
	got := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	if got != strings.TrimSpace(pinned) {
		return fmt.Errorf("rex on PATH is %q but testdata/rex/VERSION pins %q; re-baseline deliberately or use the pinned binary", got, pinned)
	}
	return nil
}

// firstLine returns the first line of a file, trimmed.
func firstLine(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("%s is empty", path)
	}
	return strings.TrimSpace(sc.Text()), nil
}

// method keeps the interface facts of one method description: its schemas
// (a block method's arguments are its "args_schema") and the actions it
// offers, by name and category.
func method(m map[string]any) map[string]any {
	out := map[string]any{"name": m["name"]}
	for _, k := range []string{"invoke", "local", "input_schema", "args_schema", "output_schema", "events", "data"} {
		if v, ok := m[k]; ok {
			out[k] = strip(v)
		}
	}
	if acts, ok := m["actions"].([]any); ok {
		out["actions"] = actions(acts)
	}
	return out
}

// actions keeps the name and category of each action. Titles,
// descriptions and search keywords are text, so they are left out like
// every prose keyword (nemo keeps the titles it shows in its own code).
func actions(acts []any) []any {
	out := []any{}
	for _, a := range acts {
		am, _ := a.(map[string]any)
		keep := map[string]any{}
		for _, k := range []string{"name", "category", "no_palette", "repeats"} {
			if v, ok := am[k]; ok {
				keep[k] = v
			}
		}
		out = append(out, keep)
	}
	return out
}

// nameMaps are schema keywords whose object keys are names (fields,
// definitions, events), not keywords, so their keys are never stripped.
var nameMaps = map[string]bool{
	"properties": true, "patternProperties": true, "$defs": true,
	"definitions": true, "dependentSchemas": true,
}

func strip(v any) any {
	switch t := v.(type) {
	case map[string]any:
		o := map[string]any{}
		for k, x := range t {
			if proseKeys[k] {
				// A prose keyword holds a string; a schema under the same
				// name can only appear inside a name map (handled below).
				continue
			}
			if nameMaps[k] {
				if names, ok := x.(map[string]any); ok {
					m := map[string]any{}
					for name, sub := range names {
						m[name] = strip(sub)
					}
					o[k] = m
					continue
				}
			}
			o[k] = strip(x)
		}
		return o
	case []any:
		o := make([]any, len(t))
		for i, x := range t {
			o[i] = strip(x)
		}
		return o
	}
	return v
}

func write(path string, v any) {
	must(os.MkdirAll(filepath.Dir(path), 0o755))
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	must(enc.Encode(v))
	must(os.WriteFile(path, b.Bytes(), 0o644))
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
