// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"image/color"
	"strings"
	"sync"
	"testing"
)

// covers: PLUG-IDLE-001
func TestDeferredPanel(t *testing.T) {
	for _, name := range KnownEngines {
		if !Available(name) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			v := NewPanel(Options{Engine: name, Cols: 80, Rows: 24})
			defer v.Close()
			v.Resize(90, 31)
			v.SetCellSize(9, 18)
			v.SetTheme(Theme{Foreground: color.White})
			if x, y := v.Size(); x != 90 || y != 31 || EngineOf(v) != name {
				t.Fatalf("size=%d,%d engine=%s", x, y, EngineOf(v))
			}
			d := v.(interface{ allocated() bool })
			if d.allocated() {
				t.Error("early allocation")
			}
			ns, ok := v.(interface{ NativeSnapshot() ([]byte, error) })
			if ok != (name == "libghostty-vt") {
				t.Fatal("snapshot support changed")
			}
			var group sync.WaitGroup
			for range 4 {
				group.Go(func() { _, _ = v.Write([]byte("Hello")); _, _ = v.Size() })
			}
			group.Wait()
			if !d.allocated() || !strings.Contains(v.Text(TextOptions{Trim: true}), strings.Repeat("Hello", 4)) {
				t.Error("lost concurrent activation")
			}
			if ok {
				if b, e := ns.NativeSnapshot(); e != nil || len(b) == 0 {
					t.Errorf("native snapshot: %v", e)
				}
			}
			idle := NewPanel(Options{})
			_ = idle.Close()
			_, _ = idle.Write([]byte("x"))
			if idle.(interface{ allocated() bool }).allocated() {
				t.Error("closed panel reactivated")
			}
		})
	}
}
