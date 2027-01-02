// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

// Workloads that go through each implementation's own CLI or an attached
// stream: command latency, typing latency, nemo cp and nemo forward.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

func init() {
	workloads = append(workloads,
		workload{"cli", "the CLI's own cost: 40 runs each of ls and of capture on a block, against a running server", cliWorkload},
		workload{"typing", "keystroke to echo on an attached stream, for a block running cat: 300 keys 20 ms apart, as typed, then 300 back to back, as key repeat or a paste", typingWorkload},
		workload{"cp", "nemo cp / rex cp: one 256 MiB file up and down, then a tree of 2,000 4 KiB files up and down", cpWorkload},
		workload{"forward", "forward new -L to a local TCP target: 200 fresh connections with one round trip each, 1,000 round trips on one connection, 512 MiB each way", forwardWorkload},
	)
}

// cliRun runs the server's binary as a client and returns the wall time
// and the CPU time the CLI process used.
func (s *server) cliRun(timeout time.Duration, args ...string) (time.Duration, time.Duration, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.bin, append([]string{"-S", "unix://" + s.sock}, args...)...)
	cmd.Env, cmd.Dir = s.env, s.dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	t0 := time.Now()
	err := cmd.Run()
	wall := time.Since(t0)
	var cpu time.Duration
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		cpu = time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	if err != nil {
		return wall, cpu, out.Bytes(), fmt.Errorf("%s %s: %v: %s", filepath.Base(s.bin), strings.Join(args, " "), err, bytes.TrimSpace(out.Bytes()))
	}
	return wall, cpu, out.Bytes(), nil
}

func cliWorkload(s *server) (result, error) {
	c, err := s.dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if _, err := newSession(c, "cli", []string{"/bin/sh", "-c", "seq 1 2000; exec sleep 600"}); err != nil {
		return nil, err
	}
	time.Sleep(300 * time.Millisecond)
	r := result{}
	for _, cmd := range [][]string{{"ls"}, {"capture", "-s", "cli"}} {
		var walls, cpus []time.Duration
		for i := 0; i < 40; i++ {
			w, cpu, _, err := s.cliRun(30*time.Second, cmd...)
			if err != nil {
				return nil, err
			}
			walls, cpus = append(walls, w), append(cpus, cpu)
		}
		r[cmd[0]+"_p50_ms"] = ms(pct(walls, .5))
		r[cmd[0]+"_p90_ms"] = ms(pct(walls, .9))
		r[cmd[0]+"_cli_cpu_ms"] = ms(pct(cpus, .5))
	}
	return r, nil
}

func typingWorkload(s *server) (result, error) {
	c, err := s.dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	cr, err := newSession(c, "typing", []string{"/bin/cat"})
	if err != nil {
		return nil, err
	}
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	if err := call(c, "session.attach", map[string]string{"session_id": sid}, nil); err != nil {
		return nil, err
	}
	dc, raw, err := openStream(c, s.ep, sid, bid)
	if err != nil {
		return nil, err
	}
	defer dc.Close()
	got := make(chan []byte, 1024)
	go func() {
		defer close(got)
		for {
			var b []byte
			if raw {
				m, err := dc.ReadRaw(context.Background())
				if err != nil {
					return
				}
				b = m
			} else {
				f, err := dc.Read(context.Background())
				if err != nil {
					return
				}
				b = f.Data
			}
			got <- b
		}
	}()
	write := func(d string) error {
		return call(c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write", "args": map[string]any{"data": d}}, nil)
	}
	drain := func(d time.Duration) {
		for t := time.After(d); ; {
			select {
			case <-got:
			case <-t:
				return
			}
		}
	}
	drain(500 * time.Millisecond) // the snapshot
	r := result{}
	for _, gap := range []time.Duration{20 * time.Millisecond, 0} {
		lat, err := typeKeys(write, drain, got, gap)
		if err != nil {
			return nil, err
		}
		name := "echo"
		if gap == 0 {
			name = "burst_echo"
		}
		r[name+"_p50_ms"], r[name+"_p90_ms"], r[name+"_p99_ms"] = ms(pct(lat, .5)), ms(pct(lat, .9)), ms(pct(lat, .99))
	}
	return r, nil
}

// typeKeys writes 300 keys, gap apart, and times each one's echo.
func typeKeys(write func(string) error, drain func(time.Duration), got chan []byte, gap time.Duration) ([]time.Duration, error) {
	var lat []time.Duration
	for i := 0; i < 300; i++ {
		time.Sleep(gap)
		if i%50 == 49 {
			if err := write("\r"); err != nil {
				return nil, err
			}
			drain(100 * time.Millisecond)
		}
		ch := string(rune('a' + i%26))
		t0 := time.Now()
		if err := write(ch); err != nil {
			return nil, err
		}
		for seen := false; !seen; {
			select {
			case b, ok := <-got:
				if !ok {
					return nil, fmt.Errorf("stream ended")
				}
				seen = bytes.Contains(b, []byte(ch))
			case <-time.After(5 * time.Second):
				return nil, fmt.Errorf("no echo of %q", ch)
			}
		}
		lat = append(lat, time.Since(t0))
	}
	return lat, nil
}

func cpWorkload(s *server) (result, error) {
	c, err := s.dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if _, err := newSession(c, "cp", []string{"/bin/sleep", "600"}); err != nil {
		return nil, err
	}
	// Server-side paths are absolute and inside this run's directory:
	// nothing may land in the account's real home.
	local, far := filepath.Join(s.dir, "local"), filepath.Join(s.dir, "far")
	for _, d := range []string{local, far, filepath.Join(local, "tree")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	const big = 256 << 20
	f, err := os.Create(filepath.Join(local, "big.bin"))
	if err != nil {
		return nil, err
	}
	if _, err := io.CopyN(f, rand.Reader, big); err != nil {
		return nil, err
	}
	f.Close()
	small := make([]byte, 4096)
	for i := 0; i < 2000; i++ {
		_, _ = rand.Read(small)
		if err := os.WriteFile(filepath.Join(local, "tree", fmt.Sprintf("f%04d", i)), small, 0o600); err != nil {
			return nil, err
		}
	}
	r := result{}
	step := func(name string, args ...string) error {
		_, cpu0 := s.rss()
		w, cpu, _, err := s.cliRun(5*time.Minute, append([]string{"cp", "-s", "cp"}, args...)...)
		if err != nil {
			return err
		}
		_, cpu1 := s.rss()
		r[name+"_ms"] = ms(w)
		r[name+"_cli_cpu_ms"] = ms(cpu)
		r[name+"_srv_cpu_ms"] = ms(cpu1 - cpu0)
		return nil
	}
	if err := step("big_up", filepath.Join(local, "big.bin"), ":"+filepath.Join(far, "big.bin")); err != nil {
		return nil, err
	}
	if err := step("big_down", ":"+filepath.Join(far, "big.bin"), filepath.Join(local, "big2.bin")); err != nil {
		return nil, err
	}
	for _, p := range []string{filepath.Join(far, "big.bin"), filepath.Join(local, "big2.bin")} {
		if fi, err := os.Stat(p); err != nil || fi.Size() != big {
			return nil, fmt.Errorf("%s did not arrive whole: %v", filepath.Base(p), err)
		}
	}
	r["big_up_mib_s"] = 256 / (r["big_up_ms"] / 1000)
	r["big_down_mib_s"] = 256 / (r["big_down_ms"] / 1000)
	if err := step("tree_up", "-r", filepath.Join(local, "tree"), ":"+filepath.Join(far, "tree")); err != nil {
		return nil, err
	}
	if err := step("tree_down", "-r", ":"+filepath.Join(far, "tree"), filepath.Join(local, "tree2")); err != nil {
		return nil, err
	}
	if ents, err := os.ReadDir(filepath.Join(local, "tree2")); err != nil || len(ents) != 2000 {
		return nil, fmt.Errorf("the tree did not arrive whole: %d files, %v", len(ents), err)
	}
	return r, nil
}

// target is a TCP server for the forward workload. The first byte of a
// connection picks what it does: E echoes, S swallows everything and
// answers with the count, G sends the number of bytes that follows.
func target() (net.Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer nc.Close()
				mode := make([]byte, 1)
				if _, err := io.ReadFull(nc, mode); err != nil {
					return
				}
				switch mode[0] {
				case 'E':
					_, _ = io.Copy(nc, nc)
				case 'S':
					n, _ := io.Copy(io.Discard, nc)
					_ = binary.Write(nc, binary.BigEndian, n)
				case 'G':
					var n int64
					if binary.Read(nc, binary.BigEndian, &n) != nil {
						return
					}
					_, _ = io.CopyN(nc, zeroReader{}, n)
				}
			}()
		}
	}()
	return ln, nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func forwardWorkload(s *server) (result, error) {
	c, err := s.dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if _, err := newSession(c, "fw", []string{"/bin/sleep", "600"}); err != nil {
		return nil, err
	}
	tl, err := target()
	if err != nil {
		return nil, err
	}
	defer tl.Close()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	here := fmt.Sprintf("127.0.0.1:%d", port)
	cmd := exec.Command(s.bin, "-S", "unix://"+s.sock, "forward", "new", "-s", "fw",
		"-L", fmt.Sprintf("%d:%s", port, tl.Addr().String()))
	cmd.Env, cmd.Dir = s.env, s.dir
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var once sync.Once
	stopCLI := func() {
		once.Do(func() {
			_ = cmd.Process.Signal(os.Interrupt)
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		})
	}
	defer stopCLI()
	// echo makes one connection and one round trip.
	echo := func() error {
		nc, err := net.DialTimeout("tcp", here, 5*time.Second)
		if err != nil {
			return err
		}
		defer nc.Close()
		_ = nc.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err := nc.Write([]byte("Ex")); err != nil {
			return err
		}
		b := make([]byte, 1)
		_, err = io.ReadFull(nc, b)
		return err
	}
	ready := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if echo() == nil {
			ready = true
			break
		}
	}
	if !ready {
		stopCLI() // the log is complete, and no longer written, once it has exited
		return nil, fmt.Errorf("the forward never carried a connection: %s", bytes.TrimSpace(log.Bytes()))
	}
	_, cpu0 := s.rss()
	r := result{}
	var lat []time.Duration
	for i := 0; i < 200; i++ {
		t0 := time.Now()
		if err := echo(); err != nil {
			return nil, err
		}
		lat = append(lat, time.Since(t0))
	}
	r["connect_rtt_p50_ms"] = ms(pct(lat, .5))
	r["connect_rtt_p90_ms"] = ms(pct(lat, .9))

	nc, err := net.Dial("tcp", here)
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(2 * time.Minute))
	if _, err := nc.Write([]byte("E")); err != nil {
		return nil, err
	}
	lat = lat[:0]
	b := make([]byte, 1)
	for i := 0; i < 1000; i++ {
		t0 := time.Now()
		if _, err := nc.Write([]byte{'p'}); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(nc, b); err != nil {
			return nil, err
		}
		lat = append(lat, time.Since(t0))
	}
	nc.Close()
	r["rtt_p50_us"] = float64(pct(lat, .5).Microseconds())
	r["rtt_p99_us"] = float64(pct(lat, .99).Microseconds())

	const n = 512 << 20
	// Up: this side writes, the target counts.
	nc, err = net.Dial("tcp", here)
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(5 * time.Minute))
	t0 := time.Now()
	if _, err := nc.Write([]byte("S")); err != nil {
		return nil, err
	}
	if _, err := io.CopyN(nc, zeroReader{}, n); err != nil {
		return nil, fmt.Errorf("up: %v", err)
	}
	_ = nc.(*net.TCPConn).CloseWrite()
	var count int64
	if err := binary.Read(nc, binary.BigEndian, &count); err != nil || count != n {
		return nil, fmt.Errorf("up: the target got %d bytes: %v", count, err)
	}
	r["up_mib_s"] = 512 / time.Since(t0).Seconds()
	nc.Close()
	// Down: the target writes, this side reads.
	nc, err = net.Dial("tcp", here)
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(5 * time.Minute))
	t0 = time.Now()
	req := append([]byte("G"), binary.BigEndian.AppendUint64(nil, n)...)
	if _, err := nc.Write(req); err != nil {
		return nil, err
	}
	got, err := io.Copy(io.Discard, nc)
	if err != nil || got != n {
		return nil, fmt.Errorf("down: got %d bytes: %v", got, err)
	}
	r["down_mib_s"] = 512 / time.Since(t0).Seconds()
	nc.Close()
	_, cpu1 := s.rss()
	r["srv_cpu_ms"] = ms(cpu1 - cpu0)
	stopCLI()
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		r["cli_cpu_ms"] = ms(time.Duration(ru.Utime.Nano() + ru.Stime.Nano()))
	}
	return r, nil
}
