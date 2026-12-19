// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

// DropForTest ends c's transport without a closing handshake, as a lost
// network does, so that the server holds the client for a while.
func DropForTest(c *Conn) { c.drop() }
