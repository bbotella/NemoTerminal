// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"strconv"
	"strings"
)

// procLaunch reads argv and the initial PATH. No other variable escapes.
func procLaunch(pid int) ([]string, []string) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(b) == 0 {
		return nil, []string{}
	}
	env, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	defer clear(env)
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), launchPath(env)
}

// procParent returns a process's parent pid, or 0.
func procParent(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}
