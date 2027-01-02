// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func windowsShellKind(path string) string {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
	switch name {
	case "powershell", "pwsh":
		return "powershell"
	case "cmd":
		return "cmd"
	default:
		return shellKinds[name]
	}
}

// A PATH search must not implicitly try the process or pane working
// directory. A path with an explicit directory uses the pane as its base.
func windowsLookPath(name, dir, pathEnv, extensions string) (string, error) {
	var candidates []string
	switch {
	case filepath.IsAbs(name):
		candidates = []string{name}
	case filepath.VolumeName(name) != "":
		return "", fmt.Errorf("drive-relative executable %q is ambiguous", name)
	case strings.ContainsAny(name, `\/`):
		candidates = []string{filepath.Join(dir, name)}
	default:
		for _, entry := range filepath.SplitList(pathEnv) {
			if filepath.IsAbs(entry) {
				candidates = append(candidates, filepath.Join(entry, name))
			}
		}
	}
	if extensions == "" {
		extensions = ".COM;.EXE;.BAT;.CMD"
	}
	ext := strings.Split(extensions, ";")
	if filepath.Ext(name) != "" {
		ext = []string{""}
	}
	for _, p := range candidates {
		for _, suffix := range ext {
			if suffix != "" && (!strings.HasPrefix(suffix, ".") || strings.ContainsAny(suffix, `/\:`)) {
				continue
			}
			if fi, err := os.Stat(p + suffix); err == nil && fi.Mode().IsRegular() {
				return p + suffix, nil
			}
		}
	}
	return "", fmt.Errorf("executable %q not found in PATH", name)
}

// A PowerShell invocation is a call with literal arguments. PowerShell
// recognizes smart single quotes as delimiters too.
func windowsShellLine(kind string, args []string) string {
	words := make([]string, 0, len(args)+1)
	if kind == "powershell" {
		words = append(words, "&")
	}
	for _, arg := range args {
		if kind == "cmd" {
			// cmd expands these even inside double quotes. Never run a modified
			// resume command. The direct Win32 launch has no such restriction.
			if strings.ContainsAny(arg, "%!\"\r\n") {
				return ""
			}
			words = append(words, `"`+arg+`"`)
		} else {
			escaped := strings.NewReplacer("'", "''", "‘", "'‘", "’", "'’", "‚", "'‚", "‛", "'‛")
			words = append(words, "'"+escaped.Replace(arg)+"'")
		}
	}
	return strings.Join(words, " ")
}

func windowsSpawn(opts TerminalOptions, find func(string) (string, error)) (string, []string, string, error) {
	args := opts.Command
	shell := opts.Shell
	if len(args) != 0 && (shell == "" || shell == "none") {
		path, err := find(args[0])
		if err != nil {
			return "", nil, "", err
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".bat", ".cmd":
			line := windowsShellLine("cmd", append([]string{path}, args[1:]...))
			if line == "" {
				return "", nil, "", fmt.Errorf("batch command cannot represent these arguments")
			}
			cmd, err := find("cmd.exe")
			if err != nil {
				return "", nil, "", err
			}
			return cmd, []string{cmd, "/d", "/v:off", "/s", "/c", `"` + line + `"`}, "", nil
		}
		return path, append([]string{path}, args[1:]...), "", nil
	}
	if shell == "" {
		for _, name := range []string{"pwsh.exe", "powershell.exe", os.Getenv("ComSpec"), "cmd.exe"} {
			if name == "" {
				continue
			}
			if p, err := find(name); err == nil {
				return p, []string{p}, windowsShellKind(p), nil
			}
		}
		return "", nil, "", fmt.Errorf("cannot find PowerShell or cmd.exe")
	}
	path, err := find(shell)
	if err != nil {
		return "", nil, "", err
	}
	kind := windowsShellKind(path)
	argv := []string{path}
	if kind == "powershell" && opts.Login != nil && !*opts.Login {
		argv = append(argv, "-NoProfile")
	}
	if (kind == "nu" || kind == "posix" || kind == "fish") && (opts.Login == nil || *opts.Login) {
		argv = append(argv, "-l")
	}
	if len(args) == 0 {
		return path, argv, kind, nil
	}
	switch kind {
	case "powershell":
		line := windowsShellLine(kind, args)
		argv = append(argv, "-Command", line+"; if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE } elseif (-not $?) { exit 1 }")
	case "cmd":
		line := windowsShellLine(kind, args)
		if line == "" {
			return "", nil, "", fmt.Errorf("cmd cannot represent these arguments, use --shell none")
		}
		argv = append(argv, "/d", "/v:off", "/s", "/c", `"`+line+`"`)
	case "nu":
		argv = append(argv, "-c", "exec ...["+nuWords(args)+"]")
	case "posix", "fish":
		if opts.Interactive {
			argv = append(argv, "-i")
		}
		argv = append(argv, "-c", "exec "+shellLine(kind, args))
	default:
		opts.Shell = "none"
		return windowsSpawn(opts, find)
	}
	return path, argv, "", nil
}
