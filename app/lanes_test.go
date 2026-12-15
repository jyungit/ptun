package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

// Drop packets from selected client UDP ports in both directions without
// closing the sockets. The QUIC connections still appear open at both ends.
func relayUDP(t *testing.T, server netip.AddrPort, blocked *sync.Map) netip.AddrPort {
	t.Helper()
	front, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	requireOK(t, err)
	var workers sync.WaitGroup
	t.Cleanup(func() { front.Close(); workers.Wait() })
	workers.Go(func() {
		peers := map[netip.AddrPort]*net.UDPConn{}
		defer func() {
			for _, c := range peers {
				c.Close()
			}
		}()
		buf := make([]byte, 65536)
		for {
			n, src, err := front.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if _, drop := blocked.Load(src.Port()); drop {
				continue
			}
			c := peers[src]
			if c == nil {
				c, err = net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(server))
				if err != nil {
					t.Error(err)
					return
				}
				peers[src] = c
				workers.Go(func() {
					reply := make([]byte, 65536)
					for {
						n, err := c.Read(reply)
						if err != nil {
							return
						}
						if _, drop := blocked.Load(src.Port()); !drop {
							front.WriteToUDPAddrPort(reply[:n], src)
						}
					}
				})
			}
			c.Write(buf[:n])
		}
	})
	return front.LocalAddr().(*net.UDPAddr).AddrPort()
}

func loopbackLanes(t *testing.T, legacyB bool) (*session, *session, *sync.Map, string) {
	t.Helper()
	key, err := parsePair(newPair())
	requireOK(t, err)
	atc, err := key.tlsConfig(false)
	requireOK(t, err)
	btc, err := key.tlsConfig(true)
	requireOK(t, err)
	if legacyB {
		btc.NextProtos = []string{"ptun/2"}
	}
	local, target := freeTCP(t), echoService(t, 33)
	opts := defaults()
	opts.Lanes = 4
	opts.Mappings = []mapping{{Local: local, Target: target, Enabled: true}}
	server := opts
	server.Role, server.UDP, server.Router = "B", 0, ""
	server.Services = []mapping{{Target: target, Enabled: true}}
	a, b := makeSession(), makeSession()
	a.state.Running, b.state.Running = true, true
	listening := make(chan netip.AddrPort, 1)
	b.discover = func(_ context.Context, tr *quic.Transport, _ func(netip.AddrPort)) {
		listening <- netip.MustParseAddrPort(loopback(tr.Conn.LocalAddr().(*net.UDPAddr).Port))
	}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })
	wg.Go(func() {
		if err := serve(ctx, btc, server, nil, b); ctx.Err() == nil {
			t.Errorf("serve: %v", err)
		}
	})
	blocked := new(sync.Map)
	select {
	case addr := <-listening:
		a.exchanged(relayUDP(t, addr, blocked))
	case <-time.After(3 * time.Second):
		t.Fatal("server did not start")
	}
	wg.Go(func() {
		if err := client(ctx, atc, opts, a); ctx.Err() == nil {
			t.Errorf("client: %v", err)
		}
	})
	waitState(t, a, func(s status) bool { return s.Paths == 4 })
	waitState(t, b, func(s status) bool { return s.Paths == 4 })
	return a, b, blocked, loopback(local)
}

func TestLaneRecovery(t *testing.T) {
	t.Parallel()
	a, b, blocked, local := loopbackLanes(t, false)
	original := a.available(0)
	if len(original) != 4 || original[0].legacy {
		t.Fatal("missing v3 connections")
	}
	for _, l := range original[:2] {
		blocked.Store(uint16(l.conn.LocalAddr().(*net.UDPAddr).Port), true)
	}
	start := time.Now()
	// Before even the first heartbeat, an unresponsive primary or secondary
	// must not strand the whole bundle in the server's pending group.
	conn, err := net.DialTimeout("tcp4", local, time.Second)
	requireOK(t, err)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	var tag [1]byte
	_, err = io.ReadFull(conn, tag[:])
	requireOK(t, err)
	if tag[0] != 33 {
		t.Fatal("wrong service")
	}
	t.Log("first session with two silent lanes", time.Since(start))
	port := int(netip.MustParseAddrPort(local).Port())
	details := a.connections(port)
	if len(details) != 1 || len(details[0].Lanes) != 2 || details[0].Lanes[0] != 3 || details[0].Lanes[1] != 4 {
		t.Fatalf("expected only the two responding lanes, got %+v", details)
	}
	waitState(t, a, func(s status) bool {
		return s.Paths == 2 && s.Lanes[0].State == "timeout" && s.Lanes[1].State == "timeout"
	})
	t.Log("two lanes isolated", time.Since(start))
	waitState(t, b, func(s status) bool { return s.Paths == 2 })
	requireOK(t, verifyEcho(local, 33))
	waitState(t, a, func(s status) bool { return s.Paths == 4 })
	waitState(t, b, func(s status) bool { return s.Paths == 4 && len(s.Lanes) == 4 })
	t.Log("restored four healthy lanes", time.Since(start))
	if time.Since(start) > 16*time.Second {
		t.Fatal("failed to replace stale lanes before QUIC idle timeout")
	}
	now := a.available(0)
	for i, l := range original {
		if (now[i] != l) != (i < 2) {
			t.Fatalf("unexpected replacement of lane %d", i+1)
		}
	}
	// A session established on the good lanes survives the other two redials.
	conn.SetDeadline(time.Now().Add(time.Second))
	_, err = conn.Write([]byte{17})
	requireOK(t, err)
	_, err = io.ReadFull(conn, tag[:])
	requireOK(t, err)
	if tag[0] != 17 {
		t.Fatal("existing session corrupted")
	}
	requireOK(t, verifyEcho(local, 33))
}

func TestLaneCapacityAndTransientLoss(t *testing.T) {
	t.Parallel()
	a, _, blocked, local := loopbackLanes(t, false)
	lanes := a.available(0)
	// Use up all stream credits on one path without sending any data.
	for i := 0; i <= int(config().MaxIncomingStreams); i++ {
		_, err := lanes[0].conn.OpenStream()
		var full *quic.StreamLimitReachedError
		if errors.As(err, &full) {
			break
		}
		requireOK(t, err)
		if i == int(config().MaxIncomingStreams) {
			t.Fatal("stream limit was not reached")
		}
	}
	port := uint16(lanes[1].conn.LocalAddr().(*net.UDPAddr).Port)
	blocked.Store(port, true)
	start := time.Now()
	requireOK(t, verifyEcho(local, 33))
	if time.Since(start) > time.Second {
		t.Fatal("slow or full lane blocked the others")
	}
	waitState(t, a, func(s status) bool { return s.Paths == 3 && s.Lanes[1].State == "timeout" })
	blocked.Delete(port)
	waitState(t, a, func(s status) bool { return s.Paths == 4 })
	for i, l := range a.available(0) {
		if lanes[i] != l {
			t.Fatalf("unexpected redial on lane %d", i+1)
		}
	}
}

func TestHealthyLaneAverage(t *testing.T) {
	a, _, _, _ := loopbackLanes(t, false)
	paths := a.available(0)
	for i, d := range []time.Duration{22 * time.Millisecond, -1, 1736477 * time.Millisecond, 26 * time.Millisecond} {
		paths[i].rtt.Store(int64(d))
	}
	s := a.snapshot()
	if s.RTT != 24 || s.Paths != 2 || s.Lanes[2].RTT != 0 || s.Lanes[2].State != "timeout" {
		t.Fatalf("unexpected lane statistics: %+v", s)
	}
	if got := a.available(2); len(got) != 2 || got[0] != paths[3] || got[1] != paths[0] {
		t.Fatal("incorrect rotation or unhealthy lane selected")
	}
}

func TestLegacyLane(t *testing.T) {
	a, _, _, local := loopbackLanes(t, true)
	l := a.available(0)[0]
	if !l.legacy {
		t.Fatal("expected v2")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := l.probe(ctx, heartbeat)
	requireOK(t, err)
	requireOK(t, verifyEcho(local, 33))
}
