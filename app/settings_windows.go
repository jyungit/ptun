package main

import (
	"errors"
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const exeSuffix = ".exe"

func exclusiveLAN(lc *net.ListenConfig) {
	// On Windows a wildcard bind can otherwise coexist with another
	// service on 127.0.0.1, sending local and LAN clients to different apps.
	lc.Control = func(_, _ string, c syscall.RawConn) error {
		const soExclusiveAddrUse = ^syscall.SO_REUSEADDR // WinSock2.h
		var sockErr error
		err := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, soExclusiveAddrUse, 1)
		})
		return errors.Join(err, sockErr)
	}
}

// Windows DPAPI ties each private key to its own Windows user account.
func protect(src []byte, encrypt bool) ([]byte, error) {
	if len(src) == 0 {
		return nil, errors.New("missing key")
	}
	input := windows.DataBlob{Size: uint32(len(src)), Data: &src[0]}
	var out windows.DataBlob
	op := windows.CryptProtectData
	if !encrypt {
		if err := windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
			return nil, err
		}
	} else if err := op(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func gateway() string {
	size := uint32(16384)
	for range 3 {
		buf := make([]byte, size)
		head := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, head, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return ""
		}
		best := ""
		metric := uint32(0)
		for a := head; a != nil; a = a.Next {
			if a.OperStatus != windows.IfOperStatusUp || best != "" && metric <= a.Ipv4Metric {
				continue
			}
			for g := a.FirstGatewayAddress; g != nil; g = g.Next {
				ip := g.Address.IP()
				if ip.To4() != nil && ip.IsPrivate() {
					best, metric = ip.String(), a.Ipv4Metric
					break
				}
			}
		}
		return best
	}
	return ""
}
