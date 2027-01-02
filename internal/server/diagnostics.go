// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type rankedSample struct {
	rank   uint64
	id     string
	values obj
}

func topSamples(rows []rankedSample, n int) map[string]any {
	result := map[string]any{}
	if len(rows) > 0 {
		slices.SortFunc(rows, func(a, b rankedSample) int {
			if a.rank != b.rank {
				return cmp.Compare(b.rank, a.rank)
			}
			return cmp.Compare(a.id, b.id)
		})
		top := make([]obj, min(len(rows), n))
		for i := range top {
			top[i] = rows[i].values
		}
		result["top"] = top
	}
	return result
}

// The common snapshot holds no terminal locks while walking the model.
// Probe the optional native accounting after the model lock is released.
func (s *Server) mDiagnostics(_ *conn, raw json.RawMessage) (any, *proto.Error) {
	start := time.Now()
	var a struct {
		Include []string
		Top     int
		Collect bool
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Top <= 0 {
		a.Top = 20
	}
	a.Top = min(100, a.Top)
	want := func(name string) bool { return slices.Contains(a.Include, name) }
	if a.Collect {
		runtime.GC()
	}
	d := map[string]any{
		"pid":         os.Getpid(),
		"instance_id": s.instanceID,
		"started_at":  s.startedAt.UTC().Format(time.RFC3339Nano),
		"at":          start.UTC().Format(time.RFC3339Nano),
	}
	var sessions, clients, terminals []rankedSample
	type terminal struct {
		sid, id, creator string
		t                *termBlock
	}
	var terms []terminal
	var windows, blocks, attachments, viewers, pending, bytes, maxBytes, backlog, maxBacklog int
	byCreator := map[string]int{}
	connected := map[*conn]int{}
	s.mu.Lock()
	ns, nc := len(s.sessions), len(s.conns)
	for _, sess := range s.sessions {
		all := sess.allBlocks()
		windows += len(sess.Windows)
		blocks += len(all)
		attachments += len(sess.clients)
		for client := range sess.clients {
			connected[client]++
		}
		if want("sessions") {
			row := o("session_id", sess.ID, "windows", len(sess.Windows), "blocks", len(all))
			if len(sess.clients) > 0 {
				row = append(row, kv{"clients", len(sess.clients)})
			}
			sessions = append(sessions, rankedSample{
				uint64(len(all)), sess.ID,
				row,
			})
		}
		for _, b := range all {
			byCreator[b.Creator]++
			if b.hasTerminalUI() {
				terms = append(terms, terminal{sess.ID, b.ID, b.Creator, b.term})
			}
		}
	}
	for c := range s.conns {
		c.mu.Lock()
		size, count := c.queuedBytes, c.pending
		c.mu.Unlock()
		pending += count
		bytes += size
		maxBytes = max(maxBytes, size)
		if want("clients") {
			row := o("client_id", c.id, "connected", c.lostAt.IsZero())
			if n := connected[c]; n != 0 {
				row = append(row, kv{"sessions", n})
			}
			if count != 0 {
				row = append(row, o("events", count, "event_bytes", size)...)
			}
			clients = append(clients, rankedSample{uint64(size), c.id, row})
		}
	}
	dirty := len(s.saveCh)
	s.mu.Unlock()
	var resident, virtual, pages, allocated uint64
	for _, term := range terms {
		t := term.t
		t.outMu.Lock()
		viewers += len(t.subs)
		for sub := range t.subs {
			sub.mu.Lock()
			size := len(sub.buf) + sub.queued
			sub.mu.Unlock()
			backlog += size
			maxBacklog = max(maxBacklog, size)
		}
		t.outMu.Unlock()
		if want("terminals") {
			var pg, rb, vb, ib uint64
			if m, ok := t.vt.(interface {
				PageMemory() (uint64, uint64, uint64, uint64)
			}); ok {
				pg, rb, vb, ib = m.PageMemory()
			}
			pages += pg
			resident += rb
			virtual += vb
			allocated += rb + ib
			terminals = append(terminals, rankedSample{
				rb + ib, term.id,
				o("session_id", term.sid, "block_id", term.id, "creator", term.creator, "allocated_bytes", rb+ib, "pages", pg),
			})
		}
	}
	counts := o("sessions", ns, "windows", windows, "blocks", blocks)
	if len(byCreator) != 0 {
		counts = append(counts, kv{"blocks_by_creator", byCreator})
	}
	counts = append(counts, o("clients", nc, "attachments", attachments, "data_streams", s.activeStreams.Load())...)
	if n := len(s.programIndex().status); n > 0 {
		counts = append(counts, kv{"plugins", n})
	}
	d["counts"] = counts
	limits := o("sessions", s.sessionLimit(), "blocks", serverBlockLimit,
		"windows_per_session", s.windowLimit(), "panes_per_window", s.paneLimit())
	var lim syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim) == nil {
		limits = append(limits, kv{"open_files", lim.Cur})
	}
	d["limits"] = limits
	state := "ok"
	if dirty != 0 {
		state = "pending"
	}
	d["queues"] = o("client_events", pending, "client_event_bytes", bytes,
		"client_event_bytes_max", maxBytes,
		"data_backlog_bytes", backlog, "data_backlog_bytes_max", maxBacklog,
		"saver_state", state)
	// Nemo uses typed decoders, and caches a single encoded control catalog.
	d["schemas"] = o("validators", 0, "validators_built", 0, "validators_dropped", 0,
		"encoded", 1, "encoded_bytes", len(helpJSON()), "encoded_built", 1, "encoded_dropped", 0)
	if want("sessions") {
		d["sessions"] = topSamples(sessions, a.Top)
	}
	if want("clients") {
		d["clients"] = topSamples(clients, a.Top)
	}
	if want("terminals") {
		section := topSamples(terminals, a.Top)
		section["live"] = len(terms)
		if viewers > 0 {
			section["viewers"] = viewers
		}
		section["suspended"] = 0
		// Blocks use live VT snapshots plus the subscriber queues reported above.
		// There is no separate per-terminal replay cache.
		section["output_cache_bytes"] = 0
		section["allocated_bytes"] = allocated
		section["pages"] = pages
		section["page_allocated_bytes"] = resident
		section["page_virtual_bytes"] = virtual
		d["terminals"] = section
	}
	if want("goroutines") {
		d["goroutines"] = goroutineStats(a.Top)
	}
	rm, summary := runtimeStats()
	d["runtime"] = summary
	if want("runtime_metrics") {
		d["runtime_metrics"] = rm
	}
	if process := processStats(); process != nil {
		d["process"] = process
	}

	d["took_us"] = time.Since(start).Microseconds()
	return d, nil
}

func runtimeStats() (map[string]any, obj) {
	var ss []metrics.Sample
	for _, m := range metrics.All() {
		if m.Kind == metrics.KindUint64 || m.Kind == metrics.KindFloat64 {
			ss = append(ss, metrics.Sample{Name: m.Name})
		}
	}
	metrics.Read(ss)
	r := make(map[string]any, len(ss))
	for _, v := range ss {
		switch v.Value.Kind() {
		case metrics.KindUint64:
			r[v.Name] = v.Value.Uint64()
		case metrics.KindFloat64:
			r[v.Name] = v.Value.Float64()
		}
	}
	mem := func(k string) uint64 { v, _ := r["/memory/classes/"+k+":bytes"].(uint64); return v }
	md := mem("metadata/mcache/inuse") + mem("metadata/mcache/free") + mem("metadata/mspan/inuse") + mem("metadata/mspan/free") + mem("metadata/other")
	return r, o("go_version", runtime.Version(), "gomaxprocs", runtime.GOMAXPROCS(0), "goroutines", runtime.NumGoroutine(),
		"threads", r["/sched/threads/total:threads"], "cgo_calls", runtime.NumCgoCall(),
		"total_bytes", mem("total"), "heap_objects_bytes", mem("heap/objects"), "heap_unused_bytes", mem("heap/unused"), "heap_free_bytes", mem("heap/free"),
		"heap_released_bytes", mem("heap/released"), "stack_bytes", mem("heap/stacks")+mem("os-stacks"), "metadata_bytes", md,
		"profiling_bytes", mem("profiling/buckets"), "other_bytes", mem("other"), "heap_objects", r["/gc/heap/objects:objects"],
		"heap_live_bytes", r["/gc/heap/live:bytes"], "heap_goal_bytes", r["/gc/heap/goal:bytes"],
		"gc_cycles", r["/gc/cycles/total:gc-cycles"], "gc_percent", r["/gc/gogc:percent"], "gc_cpu_seconds", r["/cpu/classes/gc/total:cpu-seconds"])
}

func processStats() obj {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return nil
	}
	peak := u.Maxrss
	if runtime.GOOS != "darwin" {
		peak *= 1024
	}
	p := o("cpu_user_us", u.Utime.Nano()/1000, "cpu_system_us", u.Stime.Nano()/1000, "peak_rss_bytes", peak)
	dir := "/dev/fd"
	if runtime.GOOS == "linux" {
		dir = "/proc/self/fd"
		if tasks, e := os.ReadDir("/proc/self/task"); e == nil {
			p = append(p, kv{"threads", len(tasks)})
		}
		if data, err := os.ReadFile("/proc/self/statm"); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) > 1 {
				v, _ := strconv.ParseUint(fields[0], 10, 64)
				r, _ := strconv.ParseUint(fields[1], 10, 64)
				pg := uint64(os.Getpagesize())
				p = append(p, o("virtual_bytes", v*pg, "rss_bytes", r*pg, "memory_bytes", r*pg, "memory_kind", "rss")...)
			}
		}
	}
	if files, err := os.ReadDir(dir); err == nil {
		p = append(p, kv{"open_files", max(0, len(files)-1)})
	}
	if nativeProcessStats != nil {
		p = append(p, nativeProcessStats(peak)...)
	} else {
		p = append(p, kv{"peak_memory_bytes", peak})
	}
	return p
}

var nativeProcessStats func(int64) obj

func goroutineStats(top int) map[string]any {
	var records []runtime.StackRecord
	for i := 0; i < 3; i++ {
		n := runtime.NumGoroutine() + 32
		if n > 32768 {
			break
		}
		records = make([]runtime.StackRecord, n)
		k, ok := runtime.GoroutineProfile(records)
		if ok {
			records = records[:k]
			break
		}
		records = nil
	}
	counts := map[runtime.StackRecord]int{}
	for _, r := range records {
		counts[r]++
	}
	groups := make([]rankedSample, 0, len(counts))
	for r, n := range counts {
		var stack []string
		frames := runtime.CallersFrames(r.Stack())
		for len(stack) < 32 {
			f, more := frames.Next()
			stack = append(stack, fmt.Sprintf("%s %s:%d", f.Function, filepath.Base(f.File), f.Line))
			if !more {
				break
			}
		}
		groups = append(groups, rankedSample{uint64(n), stack[0], o("count", n, "stack", stack)})
	}
	d := topSamples(groups, top)
	d["total"] = len(records)
	d["groups"] = len(groups)
	return d
}
