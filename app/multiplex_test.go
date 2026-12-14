package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestMappingBindScope(t *testing.T) {
	for _, tc := range []struct {
		allowLAN bool
		wantIP   string
	}{{false, "127.0.0.1"}, {true, "0.0.0.0"}} {
		l, err := bindLocal(t.Context(), mapping{AllowLAN: tc.allowLAN})
		requireOK(t, err)
		defer l.Close()
		if got := l.Addr().(*net.TCPAddr).IP.String(); got != tc.wantIP {
			t.Fatalf("AllowLAN=%v: bound %s, want %s", tc.allowLAN, got, tc.wantIP)
		}
	}
}

func TestLANRejectsOccupiedLoopback(t *testing.T) {
	occupied, err := net.Listen("tcp4", loopback(0))
	requireOK(t, err)
	defer occupied.Close()
	m := mapping{Local: occupied.Addr().(*net.TCPAddr).Port, AllowLAN: true}
	if l, err := bindLocal(t.Context(), m); err == nil {
		l.Close()
		t.Fatal("LAN mapping accepted a port owned by a loopback service")
	}
}

func TestRulesAndLanes(t *testing.T) {
	c := defaults()
	c.Host, c.Token, c.Pair = "localhost", "test", newPair()
	c.Mappings = []mapping{{Local: 15001, Target: 5001, Enabled: true}, {Local: 15002, Target: 5002, Enabled: true}}
	c.Services = []mapping{{Target: 5001, Enabled: true}, {Target: 5002, Enabled: true}}
	for n := 0; n <= maxLanes+1; n++ {
		c.Lanes = n
		if (c.check(true) == nil) != (n >= 1 && n <= maxLanes) {
			t.Fatalf("lane validation %d", n)
		}
	}
	c.Lanes = 4
	c.Mappings[1].Local = 15001
	c.Mappings[1].AllowLAN = true
	if c.check(true) == nil {
		t.Fatal("duplicate port accepted")
	}
	c.Mappings[1].Enabled = false
	requireOK(t, c.check(true))
	c.Role = "B"
	c.Services[1].Target = 5001
	if c.check(true) == nil {
		t.Fatal("duplicate service accepted")
	}
	c.Services[0].Enabled = false
	requireOK(t, c.check(true))
	c.Services[1].Enabled = false
	if c.check(true) == nil {
		t.Fatal("no enabled services accepted")
	}
	c.Services[0].Target = 65536
	if c.check(false) == nil {
		t.Fatal("invalid service accepted")
	}
}

func TestRollbackOnConflict(t *testing.T) {
	occupied, e := net.Listen("tcp4", loopback(0))
	requireOK(t, e)
	defer occupied.Close()
	c := defaults()
	port := freeTCP(t)
	c.Mappings = []mapping{{Local: port, Target: 7777, Enabled: true}, {Local: occupied.Addr().(*net.TCPAddr).Port, Target: 8888, Enabled: true}}
	if client(t.Context(), nil, c, nil) == nil {
		t.Fatal("occupied port not reported")
	}
	l, e := net.Listen("tcp4", loopback(port))
	requireOK(t, e)
	l.Close()
}

func echoService(t *testing.T, tag byte) int {
	l, err := net.Listen("tcp4", loopback(0))
	requireOK(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); c.Write([]byte{tag}); io.Copy(c, c) }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}
func verifyEcho(address string, tag byte) error {
	c, err := net.DialTimeout("tcp4", address, time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	data := make([]byte, 512*1024+37)
	rand.Read(data)
	if _, err = c.Write(data); err != nil {
		return err
	}
	if err = c.(*net.TCPConn).CloseWrite(); err != nil {
		return err
	}
	result, err := io.ReadAll(io.LimitReader(c, int64(len(data)+2)))
	if err != nil {
		return err
	}
	if len(result) != len(data)+1 || result[0] != tag || !bytes.Equal(data, result[1:]) {
		return fmt.Errorf("%s wrong service/data (%d bytes)", address, len(result))
	}
	return nil
}

// Exercise both scopes on this machine, without relying on a second LAN host.
func checkLANAccess(t *testing.T, localOnly, shared int) {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	requireOK(t, err)
	chosen := os.Getenv("PTUN_TEST_LAN_IP")
	for _, addr := range addrs {
		n, ok := addr.(*net.IPNet)
		if !ok || n.IP.To4() == nil || !n.IP.IsPrivate() || chosen != "" && n.IP.String() != chosen {
			continue
		}
		host := n.IP.String()
		requireOK(t, verifyEcho(fmt.Sprintf("%s:%d", host, shared), 2))
		if c, err := net.DialTimeout("tcp4", fmt.Sprintf("%s:%d", host, localOnly), 300*time.Millisecond); err == nil {
			c.Close()
			t.Fatal("loopback-only mapping accepted a LAN connection")
		}
		t.Logf("verified both mapping scopes on %s", host)
		return
	}
	if chosen != "" {
		t.Fatal("PTUN_TEST_LAN_IP must be a local private IPv4 address")
	}
	t.Log("no private IPv4 interface available for LAN test")
}

func TestMultiPort(t *testing.T) {
	if os.Getenv("FAST_PROXY_FRP_TEST") != "1" {
		t.Skip("requires local frpc/frps")
	}
	c := defaults()
	c.Host, c.Port, c.Token = "127.0.0.1", freeTCP(t), "multiport-test"
	localFRPS(t, c)
	p, q, disabled := echoService(t, 1), echoService(t, 2), echoService(t, 3)
	unavailable, e := net.Listen("tcp4", loopback(0))
	requireOK(t, e)
	off := unavailable.Addr().(*net.TCPAddr).Port
	unavailable.Close()
	c.Mappings = []mapping{{Local: freeTCP(t), Target: p, Enabled: true}, {Local: freeTCP(t), Target: q, Enabled: true, AllowLAN: true}, {Local: freeTCP(t), Target: disabled, Enabled: true}, {Local: freeTCP(t), Target: off, Enabled: true}, {Local: freeTCP(t), Target: p}}
	c.Services = []mapping{{Target: q, Enabled: true}, {Target: disabled}, {Target: p, Enabled: true}, {Target: off, Enabled: true}}
	for _, n := range []int{1, 3, 8} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			c.Lanes, c.Pair = n, newPair()
			requireOK(t, c.check(true))
			bc := c
			bc.Role, bc.UDP, bc.Lanes = "B", 0, 4
			b := makeSession()
			b.discover = func(ctx context.Context, tr *quic.Transport, update func(netip.AddrPort)) {
				update(netip.MustParseAddrPort(loopback(tr.Conn.LocalAddr().(*net.UDPAddr).Port)))
			}
			b.launch(t.TempDir(), bc)
			defer finish(t, b)
			waitState(t, b, func(s status) bool { return s.FRP == "ready" })
			a := makeSession()
			a.launch(t.TempDir(), c)
			defer finish(t, a)
			waitState(t, a, func(s status) bool { return s.Paths == n })
			waitState(t, b, func(s status) bool { return s.Paths == n })
			if conn, e := net.DialTimeout("tcp4", loopback(c.Mappings[4].Local), 300*time.Millisecond); e == nil {
				conn.Close()
				t.Fatal("disabled rule is listening")
			}
			for i, reason := range map[int]string{2: "B 端未共享", 3: "服务不可用"} {
				local := c.Mappings[i].Local
				conn, e := net.DialTimeout("tcp4", loopback(local), time.Second)
				requireOK(t, e)
				conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				n, _ := conn.Read(make([]byte, 1))
				conn.Close()
				if n != 0 {
					t.Fatal("unexpected response from forbidden or unavailable port")
				}
				waitState(t, a, func(s status) bool { return s.Ports[local].Error == reason })
			}
			checkLANAccess(t, c.Mappings[0].Local, c.Mappings[1].Local)
			var wg sync.WaitGroup
			for i := range 6 {
				wg.Go(func() {
					if e := verifyEcho(loopback(c.Mappings[i%2].Local), byte(1+i%2)); e != nil {
						t.Error(e)
					}
				})
			}
			wg.Wait()
			finish(t, a)
			for _, m := range c.Mappings {
				l, e := net.Listen("tcp4", loopback(m.Local))
				requireOK(t, e)
				l.Close()
			}
		})
	}
}
