// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"encoding/hex"
	"net"
	"os"
	"strconv"
	"strings"
)

// processTable lists every process with its parent, controlling terminal and
// start time, from /proc.
func processTable() ([]procEntry, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []procEntry
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		// After the name: state ppid pgrp session tty_nr ... starttime (22nd).
		if len(f) < 20 {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		tty, _ := strconv.ParseInt(f[4], 10, 64)
		if tty == 0 {
			tty = -1
		}
		start, _ := strconv.ParseInt(f[19], 10, 64)
		out = append(out, procEntry{pid: pid, ppid: ppid, tty: tty, start: start})
	}
	return out, nil
}

// listListeners finds the listening TCP sockets of pids from /proc/net and
// the processes' descriptors. partial is true when a process's descriptors
// could not be read.
func listListeners(pids []int) ([]listener, bool) {
	socks := map[string]listener{} // inode -> address and port
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		readProcNet(f, socks)
	}
	var ls []listener
	partial := false
	for _, pid := range pids {
		dir := "/proc/" + strconv.Itoa(pid) + "/fd"
		ents, err := os.ReadDir(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				partial = true
			}
			continue
		}
		for _, e := range ents {
			target, err := os.Readlink(dir + "/" + e.Name())
			if err != nil || !strings.HasPrefix(target, "socket:[") {
				continue
			}
			inode := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
			if l, ok := socks[inode]; ok {
				l.pid = pid
				ls = append(ls, l)
			}
		}
	}
	return ls, partial
}

// readProcNet adds the listening sockets of one /proc/net table.
func readProcNet(path string, socks map[string]listener) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 || fields[3] != "0A" { // 0A: LISTEN
			continue
		}
		host, port, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		p, err := strconv.ParseUint(port, 16, 16)
		if err != nil {
			continue
		}
		ip := procNetIP(host)
		if ip == nil {
			continue
		}
		socks[fields[9]] = listener{address: normalizeAddress(ip.String()), port: int(p)}
	}
}

// procNetIP decodes an address of /proc/net: 32-bit words in host (little
// endian) order.
func procNetIP(h string) net.IP {
	b, err := hex.DecodeString(h)
	if err != nil || (len(b) != 4 && len(b) != 16) {
		return nil
	}
	ip := make(net.IP, len(b))
	for w := 0; w < len(b); w += 4 {
		ip[w], ip[w+1], ip[w+2], ip[w+3] = b[w+3], b[w+2], b[w+1], b[w]
	}
	return ip
}
