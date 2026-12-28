package main

import (
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func procAddress(field string) (netip.AddrPort, bool) {
	host, port, ok := strings.Cut(field, ":")
	ip, e := strconv.ParseUint(host, 16, 32)
	n, e2 := strconv.ParseUint(port, 16, 16)
	var b [4]byte
	binary.NativeEndian.PutUint32(b[:], uint32(ip))
	return netip.AddrPortFrom(netip.AddrFrom4(b), uint16(n)), ok && e == nil && e2 == nil
}

// /proc only exposes file descriptors permitted to the current user.
func resolveOwners(active []*flow) {
	pending := make(map[tcpPair]*flow)
	for _, f := range active {
		if f.owner == nil {
			peer := f.tcp.RemoteAddr().(*net.TCPAddr).AddrPort()
			self := f.tcp.LocalAddr().(*net.TCPAddr).AddrPort()
			pending[tcpPair{peer, self}] = f
			f.owner = &processOwner{}
		}
	}
	if len(pending) == 0 {
		return
	}
	table, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return
	}
	sockets := make(map[string]*flow)
	for line := range strings.Lines(string(table)) {
		cols := strings.Fields(line)
		if len(cols) < 10 || cols[3] != "01" || cols[9] == "0" {
			continue
		}
		local, ok := procAddress(cols[1])
		remote, ok2 := procAddress(cols[2])
		if f := pending[tcpPair{local, remote}]; ok && ok2 && f != nil {
			sockets["socket:["+cols[9]+"]"] = f
		}
	}
	if len(sockets) == 0 {
		return
	}
	dirs, _ := os.ReadDir("/proc")
	for _, dir := range dirs {
		pid, e := strconv.ParseUint(dir.Name(), 10, 32)
		if e != nil {
			continue
		}
		base := "/proc/" + dir.Name()
		files, _ := os.ReadDir(base + "/fd")
		for _, file := range files {
			link, _ := os.Readlink(base + "/fd/" + file.Name())
			if f := sockets[link]; f != nil {
				var name string
				if exe, e := os.Readlink(base + "/exe"); e == nil {
					name = filepath.Base(exe)
				}
				f.owner = &processOwner{PID: uint32(pid), Process: name}
				delete(sockets, link)
				if len(sockets) == 0 {
					return
				}
			}
		}
	}
}
