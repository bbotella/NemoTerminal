// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type sampleStream [][]byte

func (s *sampleStream) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	if len(*s) == 0 {
		<-ctx.Done()
		return 0, nil, ctx.Err()
	}
	p := (*s)[0]
	*s = (*s)[1:]
	return websocket.MessageBinary, p, nil
}

// covers: MEDIA-SILENT-001
func TestRecordingSize(t *testing.T) {
	for _, test := range []struct {
		name   string
		stream sampleStream
		want   []byte
	}{
		{"idle", sampleStream{}, nil},
		{"ended", sampleStream{nil}, nil},
		{"partial", sampleStream{{1, 2, 3, 4}, {0, 0, 0, 0, 5, 6, 7, 8}, nil}, []byte{1, 2, 3, 4, 0, 0, 0, 0, 5, 6, 7, 8}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "recording.wav")
			n, err := receiveSamples(context.Background(), &test.stream, dst, 50*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			if n != int64(len(test.want)) || len(b) != len(test.want)+44 || !bytes.Equal(b[44:], test.want) || binary.LittleEndian.Uint32(b[4:]) != uint32(36+n) || binary.LittleEndian.Uint32(b[40:]) != uint32(n) {
				t.Fatalf("invalid recording with %d data bytes (file %d)", n, len(b))
			}
			if _, err := receiveSamples(context.Background(), &test.stream, dst, time.Second); err == nil {
				t.Fatal("overwrote prior recording")
			}
			after, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(b, after) {
				t.Fatal("damaged prior recording")
			}
		})
	}
	bad := sampleStream{{1, 2, 3}, nil}
	path := filepath.Join(t.TempDir(), "bad.wav")
	if _, e := receiveSamples(context.Background(), &bad, path, time.Second); e == nil {
		t.Fatal("accepted a partial sample")
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("retained failed output")
	}
}
