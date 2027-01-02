// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/binary"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// Request only listening sockets. MIB_TCP{,6}ROW_OWNER_PID store
// addresses and ports in network byte order, counts and owner PIDs in
// host order. Ignore every process outside the requested pane.
func listListeners(pids []int) ([]listener, bool) {
	wanted := map[uint32]bool{}
	for _, pid := range pids {
		wanted[uint32(pid)] = true
	}
	var result []listener
	partial := false
	for _, af := range []uintptr{windows.AF_INET, windows.AF_INET6} {
		data := make([]byte, 16<<10)
		ok := false
		for range 4 {
			n := uint32(len(data))
			r, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&n)), 0, af, 3, 0) // TCP_TABLE_OWNER_PID_LISTENER
			if r == 0 {
				ok = true
				break
			}
			if r != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || n > 16<<20 || n <= uint32(len(data)) {
				break
			}
			data = make([]byte, n)
		}
		if !ok {
			partial = true
			continue
		}
		size, ip, ipSize, port, owner := 24, 4, 4, 8, 20
		if af == windows.AF_INET6 {
			size, ip, ipSize, port, owner = 56, 0, 16, 20, 52
		}
		n := int(binary.LittleEndian.Uint32(data))
		if n < 0 || n > (len(data)-4)/size {
			partial = true
			continue
		}
		for i := range n {
			row := data[4+i*size:]
			pid := binary.LittleEndian.Uint32(row[owner:])
			if wanted[pid] {
				result = append(result, listener{pid: int(pid), address: normalizeAddress(net.IP(row[ip : ip+ipSize]).String()), port: int(binary.BigEndian.Uint16(row[port:]))})
			}
		}
	}
	return result, partial
}
