// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"time"
)

func printServerDiagnostics(w io.Writer, d map[string]any) {
	us, _ := d["took_us"].(float64)
	fmt.Fprintf(w, "diagnostics: collected in %s\n", time.Duration(us)*time.Microsecond)
	metric := func(section, key string) string {
		group, _ := d[section].(map[string]any)
		if group[key] == nil {
			return "n/a"
		}
		return num(group[key])
	}
	size := func(section, key string) string {
		group, _ := d[section].(map[string]any)
		n, ok := group[key].(float64)
		if !ok {
			return "n/a"
		}
		if n < 1024 {
			return fmt.Sprintf("%.0f B", n)
		}
		if n < 1<<20 {
			return fmt.Sprintf("%.1f KiB", n/1024)
		}
		return fmt.Sprintf("%.1f MiB", n/(1<<20))
	}
	fmt.Fprintf(w, "  memory: %s resident, %s peak resident\n",
		size("process", "rss_bytes"), size("process", "peak_rss_bytes"))
	fmt.Fprintf(w, "  go heap: %s in objects, %s live, %s released\n",
		size("runtime", "heap_objects_bytes"), size("runtime", "heap_live_bytes"), size("runtime", "heap_released_bytes"))
	fmt.Fprintf(w, "  runtime: %s goroutines, %s threads, %s collections\n",
		metric("runtime", "goroutines"), metric("runtime", "threads"), metric("runtime", "gc_cycles"))
	fmt.Fprintf(w, "  terminals: %s live, %s allocated across %s pages\n",
		metric("terminals", "live"), size("terminals", "allocated_bytes"), metric("terminals", "pages"))
	fmt.Fprintf(w, "  clients: %s connected, %s attachments, %s data streams\n",
		metric("counts", "clients"), metric("counts", "attachments"), metric("counts", "data_streams"))
	fmt.Fprintf(w, "  queues: %s events, %s pending data\n",
		metric("queues", "client_events"), size("queues", "data_backlog_bytes"))
}
