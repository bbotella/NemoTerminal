// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// covers: WIN-SSH-001
func TestStdioLocalOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEMO_RUNTIME_DIR", dir)
	t.Setenv("REX_SERVER", "ssh://unused.invalid")
	t.Setenv("NEMO_AUTOSTART", "0")
	for _, verb := range []string{"autostart-status", "dial-stdio"} {
		if code, out, err := nemo(t, "--timeout=1s", "__internal", verb); code == 0 || out != "" || strings.Contains(err, "unused.invalid") {
			t.Fatalf("%s followed an inherited remote endpoint or started a server: code %d, %q, %q", verb, code, out, err)
		}
		if code, out, err := nemo(t, "-S", "ssh://unused.invalid", "__internal", verb); code != exitUsage || out != "" || !strings.Contains(err, "default local") {
			t.Fatal("accepted a nonlocal destination", verb, code, err)
		}
	}
}

// covers: WIN-SSH-001
func TestStdioRelay(t *testing.T) {
	for _, closeInput := range []bool{false, true} {
		func() {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			left, right := net.Pipe()
			defer left.Close()
			deadline, _ := ctx.Deadline()
			left.SetDeadline(deadline)
			right.SetDeadline(deadline)
			local, channel := net.Pipe()
			defer local.Close()
			defer channel.Close()
			local.SetDeadline(deadline)
			channel.SetDeadline(deadline)
			result := make(chan error, 1)
			go func() { result <- relayStdio(ctx, right, channel, channel) }()
			for _, ends := range [][2]net.Conn{{local, left}, {left, local}} {
				const msg = "\x00\x01\xff\xfe\n\r"
				if _, err := io.WriteString(ends[0], msg); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, len(msg))
				if _, err := io.ReadFull(ends[1], buf); err != nil || string(buf) != msg {
					t.Fatal("stream content", err)
				}
			}
			if closeInput {
				local.Close()
			} else {
				left.Close()
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal("relay", err)
				}
			case <-ctx.Done():
				t.Fatal("relay still open")
			}
		}()
	}
}
