// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Listening ports of a block's programs (TERM-PORTS-001, TERM-PORTS-002).

// procEntry is one process of the system's process table.
type procEntry struct {
	pid, ppid int
	tty       int64 // controlling terminal's device, -1 for none
	start     int64 // start time, for ordering processes that share a socket
}

// listener is one listening socket and a process that holds it.
type listener struct {
	pid     int
	address string
	port    int
}

type portKey struct {
	address string
	port    int
	pid     int
}

// portsState is what the scans remember. Guarded by termExt.mu.
type portsState struct {
	firstSeen map[portKey]time.Time
	procs     map[int]*ProcInfo // described when their first port was found
	last      string            // the last reported ports and processes, for ports_changed
	activity  atomic.Bool       // output or input since the last background scan
}

// Background scans (nemo-choice): while the block has output or input, at
// most every portsBusyInterval; otherwise every portsIdleInterval.
const (
	portsTick         = time.Second
	portsBusyInterval = 2 * time.Second
	portsIdleInterval = 5 * time.Minute
	maxPortsReply     = 2000 // entries; more are left out and the reply is truncated
)

// blockPIDs returns the processes that belong to the terminal: the child,
// its descendants, and every process whose controlling terminal is the
// child's.
func blockPIDs(child int, table []procEntry) []int {
	tty := int64(-1)
	kids := map[int][]int{}
	for _, p := range table {
		kids[p.ppid] = append(kids[p.ppid], p.pid)
		if p.pid == child {
			tty = p.tty
		}
	}
	in := map[int]bool{child: true}
	queue := []int{child}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, k := range kids[p] {
			if !in[k] {
				in[k] = true
				queue = append(queue, k)
			}
		}
	}
	if tty > 0 {
		for _, p := range table {
			if p.tty == tty {
				in[p.pid] = true
			}
		}
	}
	out := make([]int, 0, len(in))
	for p := range in {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

// normalizeAddress writes an address as an IP literal: IPv4 mapped into
// IPv6 becomes plain IPv4, and a zone is given as an interface index.
func normalizeAddress(a string) string {
	host, zone, _ := strings.Cut(a, "%")
	ip := net.ParseIP(host)
	if ip == nil {
		return a
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	s := ip.String()
	if zone != "" {
		if _, err := strconv.Atoi(zone); err != nil {
			if ifc, err := net.InterfaceByName(zone); err == nil {
				zone = strconv.Itoa(ifc.Index)
			}
		}
		s += "%" + zone
	}
	return s
}

// scanPorts looks at the block's processes now and updates the state. It
// returns the reply; changed is true when the ports or their processes differ
// from the last scan's.
func (t *termBlock) scanPorts() (reply obj, changed bool) {
	t.mu.Lock()
	exited := t.exited
	t.mu.Unlock()
	if exited || t.cmd == nil || t.cmd.Process == nil {
		return o("status", "unsupported", "ports", []any{}, "processes", []any{}), false
	}
	status := "ok"
	table, err := processTable()
	if err != nil {
		return o("status", "unsupported", "ports", []any{}, "processes", []any{}), false
	}
	pids := blockPIDs(t.cmd.Process.Pid, table)
	start := map[int]int64{}
	for _, p := range table {
		start[p.pid] = p.start
	}
	ls, partial := listListeners(pids)
	if partial {
		status = "partial"
	}
	// One entry per address and port: the earliest started process that
	// holds the socket.
	byAddr := map[[2]string]listener{}
	for _, l := range ls {
		k := [2]string{l.address, strconv.Itoa(l.port)}
		if old, ok := byAddr[k]; ok && (start[old.pid] < start[l.pid] || (start[old.pid] == start[l.pid] && old.pid < l.pid)) {
			continue
		}
		byAddr[k] = l
	}
	now := time.Now().UTC().Truncate(time.Second)
	t.ext.mu.Lock()
	ps := &t.ext.ports
	if ps.firstSeen == nil {
		ps.firstSeen, ps.procs = map[portKey]time.Time{}, map[int]*ProcInfo{}
	}
	seen := map[portKey]bool{}
	var list []listener
	for _, l := range byAddr {
		k := portKey{l.address, l.port, l.pid}
		seen[k] = true
		if _, ok := ps.firstSeen[k]; !ok {
			ps.firstSeen[k] = now
		}
		list = append(list, l)
	}
	for k := range ps.firstSeen {
		if !seen[k] {
			delete(ps.firstSeen, k)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].port != list[j].port {
			return list[i].port < list[j].port
		}
		return list[i].address < list[j].address
	})
	used := map[int]bool{}
	ports := make([]obj, 0, len(list))
	for _, l := range list {
		used[l.pid] = true
		ports = append(ports, o("port", l.port, "address", l.address, "protocol", "tcp",
			"first_seen_at", ps.firstSeen[portKey{l.address, l.port, l.pid}].Format(time.RFC3339), "pid", l.pid))
	}
	var need []int
	for pid := range used {
		if ps.procs[pid] == nil {
			need = append(need, pid)
		}
	}
	for pid := range ps.procs {
		if !used[pid] {
			delete(ps.procs, pid)
		}
	}
	t.ext.mu.Unlock()
	// Described outside the lock: it may run lsof for the cwd.
	described := map[int]*ProcInfo{}
	for _, pid := range need {
		described[pid] = procInfo(pid, "")
	}
	t.ext.mu.Lock()
	for pid, p := range described {
		ps.procs[pid] = p
	}
	pidList := make([]int, 0, len(used))
	for pid := range used {
		pidList = append(pidList, pid)
	}
	sort.Ints(pidList)
	procs := make([]*ProcInfo, 0, len(pidList))
	for _, pid := range pidList {
		if p := ps.procs[pid]; p != nil {
			procs = append(procs, p)
		}
	}
	reply = o("status", status, "ports", ports, "processes", procs)
	if len(ports) > maxPortsReply {
		// Too many for one message: the reply keeps the first entries and
		// names a stored copy of the whole one.
		whole, _ := json.Marshal(reply)
		id := t.ext.blobs.add(string(whole), time.Now())
		keep := map[int]bool{}
		for _, l := range list[:maxPortsReply] {
			keep[l.pid] = true
		}
		var kept []*ProcInfo
		for _, p := range procs {
			if keep[p.PID] {
				kept = append(kept, p)
			}
		}
		reply = o("status", status, "ports", ports[:maxPortsReply], "processes", kept, "truncated", true, "id", id)
	}
	sig, _ := json.Marshal(o("status", status, "ports", ports, "processes", pidList))
	changed = string(sig) != ps.last && (ps.last != "" || len(ports) > 0)
	ps.last = string(sig)
	t.ext.mu.Unlock()
	return reply, changed
}

// portsReply answers the ports method; a change found by it is reported as
// ports_changed too. A truncated reply names a stored copy of the whole one.
func (t *termBlock) portsReply(emit bool) obj {
	reply, changed := t.scanPorts()
	if emit && changed {
		t.srv.blockEvent(t.block, "ports_changed", reply)
	}
	return reply
}

// noteActivity records output or input, which makes the next background
// scan come sooner.
func (t *termBlock) noteActivity() { t.ext.ports.activity.Store(true) }

// watchPorts scans in the background and reports changes as ports_changed
// (TERM-PORTS-002).
func (t *termBlock) watchPorts() {
	tick := time.NewTicker(portsTick)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case <-t.procDone:
			return
		case <-tick.C:
		}
		since := time.Since(last)
		busy := t.ext.ports.activity.Load()
		if !(busy && since >= portsBusyInterval) && since < portsIdleInterval {
			continue
		}
		t.ext.ports.activity.Store(false)
		last = time.Now()
		t.portsReply(true)
	}
}
