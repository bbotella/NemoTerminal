// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

// Command bench compares the performance of two Rex-protocol servers (the
// reference and nemo) under the same workloads. Each workload runs on a
// fresh, isolated server (its own socket, HOME and state directory), so the
// resource usage the server reports at exit belongs to that workload alone.
//
//	go run ./tools/bench -server name=/path/to/binary [-server ...] [-runs 3] [-only a,b] [-sample DIR] [-tmpdir DIR]
//
// It never reaches a server it did not start: REX_*, NEMO_* and
// OSC7577_TOKEN are dropped from the servers' environment.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type serverFlag []string

func (s *serverFlag) String() string     { return strings.Join(*s, ",") }
func (s *serverFlag) Set(v string) error { *s = append(*s, v); return nil }

var (
	servers  serverFlag
	runs     = flag.Int("runs", 3, "runs of each workload per server; the median is reported")
	only     = flag.String("only", "", "comma-separated workloads to run (default all)")
	sampleTo = flag.String("sample", "", "directory for macOS sample(1) CPU profiles of the throughput workloads")
	outJSON  = flag.String("json", "", "write all results as JSON to this file")
	pprofTo  = flag.String("pprof", "", "directory for Go CPU profiles of nemo servers (servers whose name starts with nemo), one per workload run")
	tmpDir   = flag.String("tmpdir", "/tmp", "directory for the servers' sockets, homes and state (keep it short: socket paths are limited)")
)

// server is one running server under test.
type server struct {
	name, bin string
	dir       string
	sock      string
	cmd       *exec.Cmd
	ep        clientcore.Endpoint
	started   time.Time
	ready     time.Duration
	env       []string // the servers' environment, also used for CLI runs
}

// profN numbers the CPU profiles of a run.
var profN int

func start(name, bin string) (*server, error) {
	dir, err := os.MkdirTemp(*tmpDir, "nb-")
	if err != nil {
		return nil, err
	}
	s := &server{name: name, bin: bin, dir: dir, sock: filepath.Join(dir, "s.sock")}
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") || k == "OSC7577_TOKEN" || k == "HOME" || k == "SHELL" || k == "TERM" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+home, "SHELL=/bin/sh", "TERM=xterm-256color", "LANG=C.UTF-8",
		"NEMO_RUNTIME_DIR="+filepath.Join(dir, "r"), "REX_RUNTIME_DIR="+filepath.Join(dir, "r"))
	s.env = env
	args := []string{"server", "run", "--listen", "unix://" + s.sock,
		"--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"), "--restore=false"}
	if *pprofTo != "" && strings.HasPrefix(name, "nemo") {
		profN++
		args = append(args, "--cpuprofile", filepath.Join(*pprofTo, fmt.Sprintf("%s-%03d.prof", name, profN)))
	}
	s.cmd = exec.Command(bin, args...)
	s.cmd.Env, s.cmd.Dir = env, home
	logf, _ := os.Create(filepath.Join(dir, "server.log"))
	s.cmd.Stdout, s.cmd.Stderr = logf, logf
	s.started = time.Now()
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	s.ep = clientcore.Endpoint{Network: "unix", Address: s.sock}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if c, err := s.dial(); err == nil {
			s.ready = time.Since(s.started)
			c.Close()
			return s, nil
		}
		if time.Now().After(deadline) {
			s.stop()
			return nil, fmt.Errorf("%s: server never became ready", name)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (s *server) dial() (*clientcore.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return clientcore.Dial(ctx, s.ep, clientcore.DefaultClientInfo("bench"))
}

// usage is what the server process used, from its exit status.
type usage struct {
	CPU    time.Duration // user + system
	MaxRSS int64         // bytes
}

// stop ends the server and returns its resource usage.
func (s *server) stop() usage {
	_ = s.cmd.Process.Signal(os.Interrupt)
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-done
	}
	var u usage
	if ru, ok := s.cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		u.CPU = time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
		u.MaxRSS = ru.Maxrss // bytes on macOS
	}
	os.RemoveAll(s.dir)
	return u
}

// rss returns the server's current resident size in bytes and its CPU time
// so far, from ps(1).
func (s *server) rss() (int64, time.Duration) {
	out, err := exec.Command("ps", "-o", "rss=,cputime=", "-p", strconv.Itoa(s.cmd.Process.Pid)).Output()
	if err != nil {
		return 0, 0
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return 0, 0
	}
	kb, _ := strconv.ParseInt(f[0], 10, 64)
	return kb * 1024, parseCPU(f[1])
}

// footprint returns the server's physical footprint in bytes, the memory
// macOS charges the process with, as top(1) reports it in its MEM column; or
// 0 where that is unavailable. It differs from RSS in leaving out memory the
// process gave back with madvise(MADV_FREE_REUSABLE), which macOS goes on
// counting as resident until it needs the pages: libghostty-vt returns
// compressed scrollback pages that way. (footprint(1) and vmmap(1) count
// those pages as dirty, so they are not used.)
func (s *server) footprint() int64 {
	out, err := exec.Command("top", "-l", "1", "-pid", strconv.Itoa(s.cmd.Process.Pid), "-stats", "pid,mem").Output()
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(f) != 2 || f[0] != strconv.Itoa(s.cmd.Process.Pid) {
		return 0
	}
	v := strings.TrimRight(f[1], "+-")
	unit := map[byte]float64{'B': 1, 'K': 1 << 10, 'M': 1 << 20, 'G': 1 << 30}[v[len(v)-1]]
	n, _ := strconv.ParseFloat(v[:len(v)-1], 64)
	return int64(n * unit)
}

func parseCPU(s string) time.Duration {
	var total float64
	for _, p := range strings.Split(s, ":") {
		v, _ := strconv.ParseFloat(p, 64)
		total = total*60 + v
	}
	return time.Duration(total * float64(time.Second))
}

// quiesce waits until the server's CPU time stops growing (less than 5 ms
// in 250 ms), so output it queued is processed, and returns when that began.
func (s *server) quiesce(limit time.Duration) time.Time {
	_, last := s.rss()
	lastChange := time.Now()
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		_, cpu := s.rss()
		if cpu-last > 5*time.Millisecond {
			last, lastChange = cpu, time.Now()
		} else if time.Since(lastChange) > 250*time.Millisecond {
			break
		}
	}
	return lastChange
}

func call(c *clientcore.Conn, method string, payload, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return c.Call(ctx, method, payload, out)
}

type created struct {
	SessionID      string `json:"session_id"`
	InitialWindows []struct {
		BlockIDs []string `json:"block_ids"`
	} `json:"initial_windows"`
}

// newSession creates a session whose one block runs argv.
func newSession(c *clientcore.Conn, label string, argv []string) (created, error) {
	var out created
	err := call(c, "session.create", map[string]any{"label": label, "initial_windows": []any{
		map[string]any{"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{
			"command": argv, "exit": map[string]any{"on_completion": false},
		}}}},
	}}, &out)
	return out, err
}

// result is one workload's measurements on one server.
type result map[string]float64

type workload struct {
	name, about string
	run         func(s *server) (result, error)
}

func pct(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[int(math.Min(float64(len(s)-1), math.Ceil(p*float64(len(s)))-1))]
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
func mib(b int64) float64        { return float64(b) / (1 << 20) }

// waitFile waits for path to exist.
func waitFile(path string, limit time.Duration) error {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for %s", filepath.Base(path))
}

// output runs one or more blocks that each print what gen prints, then
// measures the time until all are done and the server is quiet again.
func output(s *server, blocks int, gen string, attach bool, sample string) (result, error) {
	c, err := s.dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_, cpu0 := s.rss()
	var peak int64
	stopPeak := make(chan struct{})
	peakDone := make(chan struct{})
	go func() {
		defer close(peakDone)
		for {
			if r, _ := s.rss(); r > peak {
				peak = r
			}
			select {
			case <-stopPeak:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	// Each program waits for a go file, so creation is not timed.
	gate := filepath.Join(s.dir, "go")
	var drained sync.WaitGroup
	var streamed int64
	var mu sync.Mutex
	for i := 0; i < blocks; i++ {
		mark := filepath.Join(s.dir, fmt.Sprintf("done%d", i))
		script := fmt.Sprintf("while [ ! -e %s ]; do sleep 0.01; done; %s; touch %s", gate, gen, mark)
		cr, err := newSession(c, fmt.Sprintf("out%d", i), []string{"/bin/sh", "-c", script})
		if err != nil {
			return nil, err
		}
		if attach {
			if err := call(c, "session.attach", map[string]string{"session_id": cr.SessionID}, nil); err != nil {
				return nil, err
			}
			ctx := context.Background()
			dc, raw, err := openStream(c, s.ep, cr.SessionID, cr.InitialWindows[0].BlockIDs[0])
			if err != nil {
				return nil, fmt.Errorf("attach: %w", err)
			}
			drained.Add(1)
			go func() {
				defer drained.Done()
				defer dc.Close()
				for {
					var k int
					if raw {
						b, err := dc.ReadRaw(ctx)
						if err != nil {
							return
						}
						k = len(b)
					} else {
						f, err := dc.Read(ctx)
						if err != nil {
							return
						}
						k = len(f.Data)
					}
					mu.Lock()
					streamed += int64(k)
					mu.Unlock()
				}
			}()
		}
	}
	time.Sleep(300 * time.Millisecond)
	var prof *exec.Cmd
	if sample != "" {
		prof = exec.Command("sample", strconv.Itoa(s.cmd.Process.Pid), "4", "-mayDie", "-file", sample)
		_ = prof.Start()
	}
	t0 := time.Now()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		return nil, err
	}
	for i := 0; i < blocks; i++ {
		if err := waitFile(filepath.Join(s.dir, fmt.Sprintf("done%d", i)), 10*time.Minute); err != nil {
			return nil, err
		}
	}
	programs := time.Since(t0)
	quiet := s.quiesce(2 * time.Minute)
	total := quiet.Sub(t0)
	if total < programs {
		total = programs
	}
	rssEnd, cpu1 := s.rss()
	close(stopPeak)
	<-peakDone
	if prof != nil {
		_ = prof.Wait()
	}
	r := result{"programs_ms": ms(programs), "until_quiet_ms": ms(total), "cpu_ms": ms(cpu1 - cpu0),
		"peak_rss_mib": mib(peak), "end_rss_mib": mib(rssEnd)}
	if attach {
		// Ask the programs to end the attaches: destroying the sessions
		// ends the streams.
		var list struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
			} `json:"sessions"`
		}
		_ = call(c, "session.list", map[string]any{}, &list)
		for _, x := range list.Sessions {
			_ = call(c, "session.destroy", map[string]string{"session_id": x.SessionID}, nil) // attached above
		}
		drained.Wait()
		r["streamed_mib"] = mib(streamed)
	}
	return r, nil
}

// openStream opens a block's data stream in the reference's subprotocol,
// whose messages are the program's output bytes, or, where the server
// refuses it (nemo, DEV-005), in nemo's framed one. raw tells which.
func openStream(c *clientcore.Conn, ep clientcore.Endpoint, sid, bid string) (*clientcore.DataConn, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tk struct {
		Ticket string `json:"ticket"`
	}
	if err := c.Call(ctx, "data.connect", map[string]string{"session_id": sid, "block_id": bid,
		"data_ref_id": proto.DataRefTerminal, "subprotocol": proto.DataTerminalRex}, &tk); err == nil {
		if dc, err := clientcore.DialData(ctx, ep, tk.Ticket, proto.DataTerminalRex); err == nil {
			return dc, true, nil
		}
	}
	dc, err := c.OpenTerminal(ctx, sid, bid)
	return dc, false, err
}

var workloads = []workload{
	{"startup", "start to first accepted connection; RSS after 1 s idle", func(s *server) (result, error) {
		time.Sleep(time.Second)
		rss, cpu := s.rss()
		return result{"ready_ms": ms(s.ready), "idle_rss_mib": mib(rss), "idle_cpu_ms": ms(cpu)}, nil
	}},
	{"rpc", "control round trips: 3000 sequential session.list (10 sessions), then 16 connections x 500", func(s *server) (result, error) {
		c, err := s.dial()
		if err != nil {
			return nil, err
		}
		defer c.Close()
		for i := 0; i < 10; i++ {
			if _, err := newSession(c, fmt.Sprintf("s%d", i), []string{"/bin/sleep", "600"}); err != nil {
				return nil, err
			}
		}
		var lat []time.Duration
		t0 := time.Now()
		for i := 0; i < 3000; i++ {
			t := time.Now()
			if err := call(c, "session.list", map[string]any{}, nil); err != nil {
				return nil, err
			}
			lat = append(lat, time.Since(t))
		}
		seq := time.Since(t0)
		var mu sync.Mutex
		var plat []time.Duration
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		t1 := time.Now()
		for w := 0; w < 16; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cc, err := s.dial()
				if err != nil {
					errs <- err
					return
				}
				defer cc.Close()
				var mine []time.Duration
				for i := 0; i < 500; i++ {
					t := time.Now()
					if err := call(cc, "session.list", map[string]any{}, nil); err != nil {
						errs <- err
						return
					}
					mine = append(mine, time.Since(t))
				}
				mu.Lock()
				plat = append(plat, mine...)
				mu.Unlock()
			}()
		}
		wg.Wait()
		par := time.Since(t1)
		select {
		case err := <-errs:
			return nil, err
		default:
		}
		return result{"seq_p50_us": float64(pct(lat, .5).Microseconds()), "seq_p99_us": float64(pct(lat, .99).Microseconds()),
			"seq_per_s": 3000 / seq.Seconds(), "par_p50_us": float64(pct(plat, .5).Microseconds()),
			"par_p99_us": float64(pct(plat, .99).Microseconds()), "par_per_s": 8000 / par.Seconds()}, nil
	}},
	{"churn", "create 60 sessions (one sleeping block each; the reference allows 64), destroy them, three times; RSS after each round", func(s *server) (result, error) {
		c, err := s.dial()
		if err != nil {
			return nil, err
		}
		defer c.Close()
		r := result{}
		var create, destroy []time.Duration
		for round := 1; round <= 3; round++ {
			var ids []string
			for i := 0; i < 60; i++ {
				t := time.Now()
				cr, err := newSession(c, fmt.Sprintf("c%d", i), []string{"/bin/sleep", "600"})
				if err != nil {
					return nil, err
				}
				create = append(create, time.Since(t))
				ids = append(ids, cr.SessionID)
			}
			full, _ := s.rss()
			r[fmt.Sprintf("rss_60_r%d_mib", round)] = mib(full)
			for _, id := range ids {
				// The reference only lets an attached client destroy a
				// session; attaching is part of what is timed.
				t := time.Now()
				if err := call(c, "session.attach", map[string]string{"session_id": id}, nil); err != nil {
					return nil, err
				}
				if err := call(c, "session.destroy", map[string]string{"session_id": id}, nil); err != nil {
					return nil, err
				}
				destroy = append(destroy, time.Since(t))
			}
			time.Sleep(2 * time.Second)
			after, _ := s.rss()
			r[fmt.Sprintf("rss_after_r%d_mib", round)] = mib(after)
		}
		r["create_p50_ms"], r["create_p99_ms"] = ms(pct(create, .5)), ms(pct(create, .99))
		r["attach_destroy_p50_ms"], r["attach_destroy_p99_ms"] = ms(pct(destroy, .5)), ms(pct(destroy, .99))
		return r, nil
	}},
	{"out-lines", "one block prints 3,000,000 short lines (seq, ~21 MiB)", func(s *server) (result, error) {
		return output(s, 1, "seq 1 3000000", false, sampleFile(s, "out-lines"))
	}},
	{"out-base64", "one block prints 64 MiB of random data as base64, 76-column lines (~86 MiB)", func(s *server) (result, error) {
		return output(s, 1, "head -c 67108864 /dev/urandom | base64 -b 76", false, sampleFile(s, "out-base64"))
	}},
	{"out-color", "one block prints 400,000 lines with SGR colour changes every word (~40 MiB)", func(s *server) (result, error) {
		gen := `awk 'BEGIN{for(i=0;i<400000;i++){l="";for(j=0;j<6;j++)l=l sprintf("\033[3%d;1mword%d\033[0m ",(i+j)%8,j);print l}}'`
		return output(s, 1, gen, false, sampleFile(s, "out-color"))
	}},
	{"out-longline", "one block prints 4 lines of 4 MiB each (wrap stress)", func(s *server) (result, error) {
		return output(s, 1, "for i in 1 2 3 4; do head -c 3145728 /dev/zero | base64 | tr -d '\\n'; echo; done", false, "")
	}},
	{"out-attached", "out-lines with one client attached and reading the stream", func(s *server) (result, error) {
		return output(s, 1, "seq 1 3000000", true, "")
	}},
	{"out-parallel", "32 blocks print 300,000 lines each at once (~65 MiB in all)", func(s *server) (result, error) {
		return output(s, 32, "seq 1 300000", false, "")
	}},
	{"scrollback", "20 blocks each keep 500,000 lines of 60 characters (~580 MiB of text)", func(s *server) (result, error) {
		gen := `awk 'BEGIN{for(i=0;i<500000;i++)printf "%08d abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNO\n", i}'`
		return output(s, 20, gen, false, "")
	}},
	{"quiet-rss", "8 blocks each print 300,000 lines of 60 characters (a full scrollback), then stay quiet; RSS and footprint when the server goes quiet and 5 s and 30 s later", func(s *server) (result, error) {
		gen := `awk 'BEGIN{for(i=0;i<300000;i++)printf "%08d abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNO\n", i}'`
		r, err := output(s, 8, gen, false, "")
		if err != nil {
			return nil, err
		}
		// output returns once the server's CPU time stopped growing; idle
		// work (scrollback compression) shows in the samples after that.
		t0 := time.Now()
		_, cpu0 := s.rss()
		r["footprint_quiet_00s_mib"] = mib(s.footprint())
		for _, at := range []time.Duration{5 * time.Second, 30 * time.Second} {
			time.Sleep(time.Until(t0.Add(at)))
			rss, cpu := s.rss()
			r[fmt.Sprintf("rss_quiet_%02ds_mib", int(at.Seconds()))] = mib(rss)
			r[fmt.Sprintf("footprint_quiet_%02ds_mib", int(at.Seconds()))] = mib(s.footprint())
			r[fmt.Sprintf("cpu_quiet_%02ds_ms", int(at.Seconds()))] = ms(cpu - cpu0)
		}
		return r, nil
	}},
}

func sampleFile(s *server, name string) string {
	if *sampleTo == "" {
		return ""
	}
	return filepath.Join(*sampleTo, s.name+"-"+name+".txt")
}

func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s) == 0 {
		return 0
	}
	return s[len(s)/2]
}

func main() {
	flag.Var(&servers, "server", "name=binary of a server to test (repeat)")
	flag.Parse()
	if len(servers) == 0 {
		fmt.Fprintln(os.Stderr, "bench: give at least one -server name=binary")
		os.Exit(2)
	}
	want := map[string]bool{}
	for _, w := range strings.Split(*only, ",") {
		if w != "" {
			want[w] = true
		}
	}
	// A first launch of a new binary is slowed by the system's checks;
	// start each server once so no workload measures that.
	for _, sv := range servers {
		name, bin, _ := strings.Cut(sv, "=")
		s, err := start(name, bin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bench:", err)
			os.Exit(1)
		}
		s.stop()
	}
	all := map[string]map[string]map[string][]float64{} // workload -> server -> metric -> runs
	for _, w := range workloads {
		if len(want) > 0 && !want[w.name] {
			continue
		}
		fmt.Printf("== %s: %s\n", w.name, w.about)
		all[w.name] = map[string]map[string][]float64{}
		for run := 0; run < *runs; run++ {
			// Alternate the order, so neither server always runs warm.
			order := append([]string(nil), servers...)
			if run%2 == 1 {
				for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
					order[i], order[j] = order[j], order[i]
				}
			}
			for _, sv := range order {
				name, bin, _ := strings.Cut(sv, "=")
				s, err := start(name, bin)
				if err != nil {
					fmt.Fprintln(os.Stderr, "bench:", err)
					os.Exit(1)
				}
				saved := *sampleTo
				if run > 0 {
					*sampleTo = "" // profile the first run only
				}
				r, err := w.run(s)
				*sampleTo = saved
				u := s.stop()
				if err != nil {
					fmt.Printf("   %s on %s, run %d: %v\n", w.name, name, run+1, err)
					continue
				}
				// From the exit status: it includes the pane programs the
				// server waited for, so cpu_ms (server only) is the one to compare.
				r["cpu_incl_children_ms"] = ms(u.CPU)
				r["max_rss_mib"] = mib(u.MaxRSS)
				m := all[w.name][name]
				if m == nil {
					m = map[string][]float64{}
					all[w.name][name] = m
				}
				for k, v := range r {
					m[k] = append(m[k], v)
				}
			}
		}
		var keys []string
		for k := range all[w.name][strings.SplitN(servers[0], "=", 2)[0]] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Printf("%-20s", "metric")
		for _, sv := range servers {
			name, _, _ := strings.Cut(sv, "=")
			fmt.Printf(" %14s", name)
		}
		fmt.Println()
		for _, k := range keys {
			fmt.Printf("%-20s", k)
			for _, sv := range servers {
				name, _, _ := strings.Cut(sv, "=")
				fmt.Printf(" %14.2f", median(all[w.name][name][k]))
			}
			fmt.Println()
		}
	}
	if *outJSON != "" {
		b, _ := json.MarshalIndent(all, "", "  ")
		_ = os.WriteFile(*outJSON, b, 0o600)
	}
}
