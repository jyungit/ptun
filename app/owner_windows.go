package main

import (
	"encoding/binary"
	"net"
	"net/netip"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processOwner struct {
	PID     uint32
	Process string
}

type tcpPair struct {
	local, remote netip.AddrPort
}

var getTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// Look up only the opposite side of this session's TCP sockets. A remote
// LAN client has no matching local owner. Cache hits and misses for the
// lifetime of each socket, never by reusable port number or PID alone.
func resolveOwners(active []*flow) {
	pending := make(map[tcpPair]*flow)
	for _, f := range active {
		if f.owner == nil {
			peer := f.tcp.RemoteAddr().(*net.TCPAddr).AddrPort()
			self := f.tcp.LocalAddr().(*net.TCPAddr).AddrPort()
			pending[tcpPair{peer, self}] = f
		}
	}
	if len(pending) == 0 {
		return
	}
	table := tcpOwnerTable()
	if table == nil {
		return
	}
	names := make(map[uint32]string)
	for _, f := range pending {
		f.owner = &processOwner{}
	}
	// MIB_TCPROW_OWNER_PID contains six DWORDs. Addresses and the low
	// two bytes of each port use network order. State and PID are native.
	for len(table) >= 24 {
		row := table[:24]
		table = table[24:]
		pair := tcpPair{tcpEndpoint(row[4:12]), tcpEndpoint(row[12:20])}
		f := pending[pair]
		if f == nil {
			continue
		}
		pid := binary.LittleEndian.Uint32(row[20:])
		if pid == 0 {
			continue
		}
		name, ok := names[pid]
		if !ok {
			name = processName(pid)
			names[pid] = name
		}
		*f.owner = processOwner{PID: pid, Process: name}
		delete(pending, pair)
		if len(pending) == 0 {
			break
		}
	}
}

func tcpEndpoint(b []byte) netip.AddrPort {
	ip := netip.AddrFrom4([4]byte(b))
	return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(b[4:]))
}

func tcpOwnerTable() []byte {
	const ownerPIDConnections = 4
	size := uint32(16 * 1024)
	for range 3 {
		buf := make([]byte, size)
		code, _, _ := getTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, ownerPIDConnections, 0)
		if code == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if code != 0 || len(buf) < 4 {
			return nil
		}
		n := int(binary.LittleEndian.Uint32(buf))
		if n > (len(buf)-4)/24 {
			return nil
		}
		return buf[4 : 4+24*n]
	}
	return nil
}

func processName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var buf [1024]uint16
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:size]))
}
