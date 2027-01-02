// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockui"
)

type bytesTransferred struct{ down, up atomic.Int64 }

func (t *tunnelBlock) count(r *relay, down, up int) {
	if down > 0 {
		r.traffic.down.Add(int64(down))
		t.traffic.down.Add(int64(down))
	}
	if up > 0 {
		r.traffic.up.Add(int64(up))
		t.traffic.up.Add(int64(up))
	}
}

type rateSeries struct {
	total, peak, latest int64
	history             []int64
}

type tunnelPanel struct {
	tun       *tunnelBlock
	down, up  rateSeries
	last      time.Time
	connected bool
}

func (s *rateSeries) update(total int64, seconds float64) {
	s.latest = int64(float64(total-s.total) / seconds)
	s.peak = max(s.peak, s.latest)
	s.total = total
	if len(s.history) == 120 {
		copy(s.history, s.history[1:])
		s.history = s.history[:119]
	}
	s.history = append(s.history, s.latest)
}

func (p *tunnelPanel) sample(at time.Time) {
	if p.last.IsZero() {
		p.down.total = p.tun.traffic.down.Load()
		p.up.total = p.tun.traffic.up.Load()
		p.last = at
		return
	}
	if elapsed := at.Sub(p.last); elapsed >= 750*time.Millisecond {
		p.down.update(p.tun.traffic.down.Load(), elapsed.Seconds())
		p.up.update(p.tun.traffic.up.Load(), elapsed.Seconds())
		p.last = at
	}
}

func trafficSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	size := float64(n)
	for _, unit := range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		size /= 1024
		if size < 1024 {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
	}
	return "0 B"
}

func (s *rateSeries) graph(title string, w, h int) []string {
	summary := fmt.Sprintf("%s  %s/s    peak %s/s    total %s", title, trafficSize(s.latest), trafficSize(s.peak), trafficSize(s.total))
	rows := []string{summary}
	if h < 1 {
		return rows
	}
	width := max(1, min(120, w-12))
	data := s.history[max(0, len(s.history)-width):]
	scale := max(int64(1024), slices.Max(append([]int64{0}, data...)))
	for r := h - 1; r >= 0; r-- {
		var line strings.Builder
		label := ""
		if r == h-1 {
			label = trafficSize(scale) + "/s"
		}
		fmt.Fprintf(&line, "%10s │", label)
		line.WriteString(strings.Repeat(" ", width-len(data)))
		for _, n := range data {
			amount := int(float64(n)/float64(scale)*float64(h*8) + .5)
			line.WriteRune([]rune(" ▁▂▃▄▅▆▇█")[max(0, min(8, amount-r*8))])
		}
		rows = append(rows, line.String())
	}
	return rows
}

func (p *tunnelPanel) Draw(w, h int) []string {
	t := p.tun
	now := time.Now()
	p.sample(now)
	t.mu.Lock()
	closed, pending := t.closed, len(t.pending)
	live := make([]*relay, 0, len(t.relays))
	for r := range t.relays {
		live = append(live, r)
	}
	t.mu.Unlock()
	// A pane may be resized while moving between sessions. Drawing must
	// never wait for the tree lock in that case.
	if t.s != nil && t.s.mu.TryLock() {
		p.connected = t.blk != nil && t.blk.owner != nil
		t.s.mu.Unlock()
	}
	state := "owner disconnected"
	if p.connected {
		state = "● owner connected"
	}
	if closed {
		state = "closed"
	}
	connections := fmt.Sprintf("%d connections", len(live))
	if len(live) == 1 {
		connections = "1 connection"
	}
	if pending > 0 {
		connections += fmt.Sprintf(" · %d pending", pending)
	}
	route, mode := "", "dial · ssh -L"
	if t.dial != nil {
		route = strings.TrimSpace("client "+t.dial.ClientAddress) + "  →  " + t.target
	} else if t.listen != nil {
		route = t.address + "  →  " + strings.TrimSpace("client "+t.listen.ClientTarget)
		mode = "listen · ssh -R"
		if t.listen.SSHAgent {
			mode = "SSH agent"
		}
	}
	rows := []string{blockui.Header("Tunnel  "+state, connections, w), blockui.Header(route, mode, w)}
	depth := min(6, max(0, (h-8-min(4, len(live)))/2))
	rows = append(rows, p.down.graph("↓ download", w, depth)...)
	rows = append(rows, p.up.graph("↑ upload", w, depth)...)
	rows = append(rows, "Open connections")
	if len(live) == 0 {
		rows = append(rows, "No open connections")
	}
	slices.SortFunc(live, func(a, b *relay) int { return a.started.Compare(b.started) })
	for _, r := range live {
		if len(rows) >= h-1 {
			break
		}
		addr := r.nc.RemoteAddr().String()
		if addr == "" || addr == "@" {
			addr = r.nc.RemoteAddr().Network()
		}
		totals := fmt.Sprintf("↓ %s   ↑ %s   %s", trafficSize(r.traffic.down.Load()), trafficSize(r.traffic.up.Load()), now.Sub(r.started).Truncate(time.Second))
		rows = append(rows, blockui.Header(addr, totals, w))
	}
	return rows
}
