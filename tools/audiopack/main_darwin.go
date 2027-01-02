// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Command audiopack prints the digest of a complete signed NemoAudio bundle.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/bbotella/NemoTerminal/internal/coreaudio"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: audiopack NemoAudio.driver")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s, e := coreaudio.Digest(ctx, os.Args[1])
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	fmt.Println(s)
}
