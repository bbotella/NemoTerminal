// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"fmt"
	"io"
	"os"
	"syscall"
)

// ReadRegularFile opens with O_NONBLOCK and verifies the opened descriptor as well as the
// name, so a FIFO cannot stall a control connection after a file swap.
func ReadRegularFile(path string, limit int64) ([]byte, bool, error) {
	if limit < 0 || limit >= 1<<62 {
		return nil, false, fmt.Errorf("read limit out of range")
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !got.Mode().IsRegular() || !os.SameFile(st, got) {
		return nil, false, fmt.Errorf("file changed while opening %s", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}
