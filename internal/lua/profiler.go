// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// The interpreter checks Done between instructions. Sample the live
// frames on that thread only, without a second goroutine touching L.
// External calls get the original context (runtime.context).
type sampleContext struct {
	context.Context
	state *lua.LState
	prof  *luaProfile
}

type frameKey struct {
	Source string
	Line   int
}

type functionCount struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Line   int    `json:"line"`
	Self   int    `json:"self"`
	Total  int    `json:"total"`
}

type lineCount struct {
	Source  string `json:"source"`
	Line    int    `json:"line"`
	Samples int    `json:"samples"`
}

type luaProfile struct {
	start, next      time.Time
	interval         time.Duration
	samples, dropped int
	functions        map[frameKey]*functionCount
	lines            map[frameKey]*lineCount
	stopped          bool
}

func (p *luaProfile) attach(L *lua.LState) {
	if p == nil || p.stopped {
		return
	}
	ctx := L.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	L.SetContext(&sampleContext{ctx, L, p})
}

func (c *sampleContext) Done() <-chan struct{} {
	p := c.prof
	if !p.stopped {
		if now := time.Now(); !now.Before(p.next) {
			p.next = now.Add(p.interval)
			p.sample(c.state)
		}
	}
	return c.Context.Done()
}

func (p *luaProfile) sample(L *lua.LState) {
	if len(p.functions)+len(p.lines) >= 8192 {
		p.dropped++
		return
	}
	seen := make(map[frameKey]bool)
	for k := 0; k < 64; k++ {
		f, ok := L.GetStack(k)
		if !ok {
			break
		}
		if _, e := L.GetInfo("Sln", f, lua.LNil); e != nil || f.What == "G" || f.CurrentLine < 0 {
			continue
		}
		src := strings.TrimPrefix(f.Source, "@")
		id := frameKey{src, f.LineDefined}
		if seen[id] {
			continue
		}
		a := p.functions[id]
		if a == nil {
			name := f.Name
			if f.What == "main" {
				name = "main chunk"
			} else if name == "" || name == "?" {
				name = fmt.Sprintf("<%s:%d>", src, id.Line)
			}
			a = &functionCount{Name: name, Source: src, Line: id.Line}
			p.functions[id] = a
		}
		a.Total++
		if len(seen) == 0 {
			a.Self++
			p.samples++
			key := frameKey{src, f.CurrentLine}
			b := p.lines[key]
			if b == nil {
				b = &lineCount{Source: src, Line: f.CurrentLine}
				p.lines[key] = b
			}
			b.Samples++
		}
		seen[id] = true
	}
}

func (p *luaProfile) finish(L *lua.LState) map[string]any {
	elapsed := time.Since(p.start)
	p.stopped = true
	if ctx, ok := L.Context().(*sampleContext); ok && ctx.prof == p {
		L.SetContext(ctx.Context)
	}
	fs := make([]functionCount, 0, len(p.functions))
	ls := make([]lineCount, 0, len(p.lines))
	for _, f := range p.functions {
		fs = append(fs, *f)
	}
	for _, f := range p.lines {
		ls = append(ls, *f)
	}
	slices.SortFunc(fs, func(a, b functionCount) int {
		if a.Self != b.Self {
			return b.Self - a.Self
		}
		if a.Total != b.Total {
			return b.Total - a.Total
		}
		if a.Source != b.Source {
			return strings.Compare(a.Source, b.Source)
		}
		return a.Line - b.Line
	})
	slices.SortFunc(ls, func(a, b lineCount) int {
		if a.Samples != b.Samples {
			return b.Samples - a.Samples
		}
		if a.Source != b.Source {
			return strings.Compare(a.Source, b.Source)
		}
		return a.Line - b.Line
	})
	return map[string]any{
		"duration":  elapsed.Seconds(),
		"interval":  p.interval.Seconds(),
		"samples":   p.samples,
		"dropped":   p.dropped,
		"functions": fs,
		"lines":     ls,
	}
}
