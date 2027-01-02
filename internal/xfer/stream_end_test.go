// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package xfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type delayedEnd struct {
	archive   []byte
	requested chan struct{}
	end       chan error
}

func (d *delayedEnd) Reader(ctx context.Context) (websocket.MessageType, io.Reader, error) {
	if b := d.archive; b != nil {
		d.archive = nil
		return websocket.MessageBinary, bytes.NewReader(b), nil
	}
	close(d.requested)
	select {
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case err := <-d.end:
		return websocket.MessageBinary, bytes.NewReader(nil), err
	}
}
func (d *delayedEnd) Write(context.Context, websocket.MessageType, []byte) error {
	return errors.New("unexpected write")
}

// covers: FS-UP-002, FS-DATA-001
func TestUploadWaitsForStreamEnd(t *testing.T) {
	for _, test := range []struct {
		name string
		end  error
	}{{"end", nil}, {"disconnect", io.ErrUnexpectedEOF}} {
		t.Run(test.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "file")
			if e := os.WriteFile(file, []byte("new"), 0600); e != nil {
				t.Fatal(e)
			}
			archive, plan := pack(t, file)
			plan.Dest = filepath.Join(t.TempDir(), "destination")
			if e := os.WriteFile(plan.Dest, []byte("previous"), 0600); e != nil {
				t.Fatal(e)
			}
			fixture := &delayedEnd{archive.Bytes(), make(chan struct{}), make(chan error, 1)}
			result := make(chan error, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			go func() { result <- Receive(NewFrameReader(ctx, fixture), plan) }()
			check := func(want string) {
				b, e := os.ReadFile(plan.Dest)
				if e != nil || string(b) != want {
					t.Fatalf("destination %q, want %q (%v)", b, want, e)
				}
			}
			select {
			case err := <-result:
				t.Fatalf("upload ended before sender's final frame: %v", err)
			case <-ctx.Done():
				t.Fatal("no request for sender's end marker")
			case <-fixture.requested:
				check("previous")
			}
			fixture.end <- test.end
			if err := <-result; !errors.Is(err, test.end) {
				t.Fatal(err)
			}
			if test.end == nil {
				check("new")
			} else {
				check("previous")
			}
		})
	}
}
