// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package xfer

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// covers: TREE-DROP-001
func TestReceiveDrop(t *testing.T) {
	for _, directory := range []bool{false, true} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		filename := "sent"
		if directory {
			if e := tw.WriteHeader(&tar.Header{Name: "sent/", Mode: 0700, Typeflag: tar.TypeDir}); e != nil {
				t.Fatal(e)
			}
			filename += "/file"
		}
		if e := tw.WriteHeader(&tar.Header{Name: filename, Size: 5, Typeflag: tar.TypeReg, Mode: 0600}); e != nil {
			t.Fatal(e)
		}
		_, _ = tw.Write([]byte("hello"))
		_ = tw.Close()
		dst := filepath.Join(t.TempDir(), "received")
		bad := int64(4)
		if e := ReceiveDrop(bytes.NewReader(buf.Bytes()), dst, false, &bad); e == nil {
			t.Fatal("size mismatch accepted")
		}
		if _, e := os.Stat(dst); !os.IsNotExist(e) {
			t.Fatal("partial file", e)
		}
		if e := ReceiveDrop(&buf, dst, directory, nil); e != nil {
			t.Fatal(e)
		}
		if directory {
			dst = filepath.Join(dst, "file")
		}
		data, e := os.ReadFile(dst)
		if string(data) != "hello" || e != nil {
			t.Fatal(data, e)
		}
	}
}
