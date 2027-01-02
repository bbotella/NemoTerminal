// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockplugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

// covers: WIN-PLUGIN-001, WIN-PIPE-001
func TestWindowsPlugin(t *testing.T) {
	if os.Getenv("NEMO_HELPER_TEST") == "on" {
		var r, w uintptr
		if _, err := fmt.Sscanf(os.Getenv("REX_PLUGIN_PIPES"), "%d,%d", &r, &w); err != nil {
			t.Fatal(err)
		}
		in, out := os.NewFile(r, "input"), os.NewFile(w, "output")
		defer in.Close()
		defer out.Close()
		decoder := json.NewDecoder(in)
		var hello struct {
			Endpoint string `json:"data_endpoint"`
			Revision int    `json:"api_revision"`
		}
		if decoder.Decode(&hello) != nil || !localipc.ValidPipe(hello.Endpoint) {
			t.Fatal("invalid hello")
		}
		fmt.Fprintf(out, "{\"type\":\"welcome\",\"api_revision\":%d}\n", hello.Revision)
		var call struct {
			Token string
			ID    int
		}
		if err := decoder.Decode(&call); err != nil {
			t.Fatal(err)
		}
		token, err := base64.RawURLEncoding.DecodeString(call.Token)
		if err != nil {
			t.Fatal(err)
		}
		c, err := localipc.Dial(t.Context(), hello.Endpoint)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := c.Write(append(append([]byte{1}, token...), []byte("ok")...)); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(out, "{\"type\":\"reply\",\"id\":%d,\"result\":{}}\n", call.ID)
		_ = decoder.Decode(&call)
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p, err := Start(ctx, Config{Name: "native", Command: []string{os.Args[0], "-test.run=^TestWindowsPlugin$"}, Env: map[string]string{"NEMO_HELPER_TEST": "on"}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	conn, err := p.Dial(ctx, "test://here")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var buf [2]byte
	if _, err := io.ReadFull(conn, buf[:]); err != nil || string(buf[:]) != "ok" {
		t.Fatalf("stream %q: %v", buf, err)
	}
}
