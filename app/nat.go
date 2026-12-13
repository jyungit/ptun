package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"time"

	"github.com/quic-go/quic-go"
)

var be = binary.BigEndian

const cookie = 0x2112a442

// Request a short renewable lease on the Windows host's own gateway.
func lease(router string, port uint16, seconds uint32) (uint32, error) {
	c, err := net.DialTimeout("udp4", net.JoinHostPort(router, "5351"), time.Second)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	q := []byte{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	be.PutUint16(q[4:], port)
	be.PutUint16(q[6:], port)
	be.PutUint32(q[8:], seconds)
	c.SetDeadline(time.Now().Add(time.Second))
	if _, err = c.Write(q); err != nil {
		return 0, err
	}
	buf := make([]byte, 32)
	n, err := c.Read(buf)
	if err != nil {
		return 0, err
	}
	if n != 16 || buf[0] != 0 || buf[1] != 129 || be.Uint16(buf[2:]) != 0 || be.Uint16(buf[8:]) != port {
		return 0, fmt.Errorf("gateway refused NAT-PMP: %x", buf[:n])
	}
	return be.Uint32(buf[12:]), nil
}

func maintainLease(ctx context.Context, router string, port uint16, ready chan<- struct{}, sess *session) {
	var active bool
	for {
		lifetime, err := lease(router, port, 120)
		sess.leaseResult(err == nil && lifetime > 0)
		if ready != nil {
			close(ready)
			ready = nil
		}
		delay := 10 * time.Second
		if err == nil && lifetime > 0 {
			if !active {
				log.Printf("B UDP %d mapped (%ds lease)", port, lifetime)
			}
			active = true
			delay = time.Duration(lifetime) * time.Second / 2
		} else {
			log.Printf("NAT-PMP: %v", err)
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			if active {
				_, _ = lease(router, port, 0)
			}
			return
		}
	}
}

func mapped(packet []byte, id []byte) (netip.AddrPort, error) {
	if len(packet) < 20 || be.Uint16(packet) != 0x101 || be.Uint32(packet[4:]) != cookie ||
		!bytes.Equal(packet[8:20], id) || int(be.Uint16(packet[2:])) != len(packet)-20 {
		return netip.AddrPort{}, errors.New("bad STUN header")
	}
	var result netip.AddrPort
	for b := packet[20:]; len(b) >= 4; {
		t, n := be.Uint16(b), int(be.Uint16(b[2:]))
		padded := (n + 3) &^ 3
		if len(b) < 4+padded {
			return netip.AddrPort{}, errors.New("truncated STUN attribute")
		}
		if (t == 1 || t == 32) && n == 8 && b[5] == 1 {
			var mask uint32
			if t == 32 {
				mask = cookie
			}
			var ip [4]byte
			be.PutUint32(ip[:], be.Uint32(b[8:])^mask)
			addr := netip.AddrFrom4(ip)
			port := be.Uint16(b[6:]) ^ uint16(mask>>16)
			if port != 0 && addr.IsGlobalUnicast() && !addr.IsPrivate() {
				result = netip.AddrPortFrom(addr, port)
				if t == 32 {
					break
				}
			}
		}
		b = b[4+padded:]
	}
	if !result.IsValid() {
		return result, errors.New("no usable IPv4 mapping")
	}
	return result, nil
}

func discover(ctx context.Context, t *quic.Transport, update func(netip.AddrPort)) {
	hosts := []string{"stun.miwifi.com:3478", "stun.cloudflare.com:3478", "stun.l.google.com:19302", "stun.nextcloud.com:443"}
	buf := make([]byte, 2048)
	last := map[netip.AddrPort]time.Time{}
	for ctx.Err() == nil {
		round, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		type request struct {
			id  [12]byte
			dst netip.AddrPort
		}
		pending := make(chan request, len(hosts))
		for _, server := range hosts {
			go func() {
				name, port, _ := net.SplitHostPort(server)
				ips, err := net.DefaultResolver.LookupNetIP(round, "ip4", name)
				if err != nil || len(ips) == 0 {
					return
				}
				dst, err := netip.ParseAddrPort(net.JoinHostPort(ips[0].Unmap().String(), port))
				if err != nil || round.Err() != nil {
					return
				}
				var req request
				req.dst = dst
				rand.Read(req.id[:])
				msg := make([]byte, 20)
				be.PutUint16(msg, 1)
				be.PutUint32(msg[4:], cookie)
				copy(msg[8:], req.id[:])
				pending <- req
				_, _ = t.WriteTo(msg, net.UDPAddrFromAddrPort(dst))
			}()
		}
		waiting := map[netip.AddrPort][12]byte{}
		for round.Err() == nil {
			n, from, err := t.ReadNonQUICPacket(round, buf)
			if err != nil {
				break
			}
			for len(pending) > 0 {
				r := <-pending
				waiting[r.dst] = r.id
			}
			src, err := netip.ParseAddrPort(from.String())
			if err != nil {
				continue
			}
			id, ok := waiting[src]
			if !ok {
				continue
			}
			addr, err := mapped(buf[:n], id[:])
			if err != nil {
				continue
			}
			delete(waiting, src)
			if time.Since(last[addr]) > 12*time.Second {
				update(addr)
				last[addr] = time.Now()
			}
		}
		cancel()
		for addr, ts := range last {
			if time.Since(ts) > time.Minute {
				delete(last, addr)
			}
		}
		delay := time.Second
		if len(last) > 0 {
			delay = 13 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
