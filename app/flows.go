package main

import (
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"time"
)

type processOwner struct {
	PID     uint32
	Process string
}

type tcpPair struct {
	local, remote netip.AddrPort
}

// One local TCP socket and its own streams. Nothing here goes on the wire or
// into the profile. Upload always means A to B, including on the sharing end.
type flow struct {
	id                      string
	tcp                     *net.TCPConn
	streams                 bundle
	lanes                   []int
	established             time.Time
	setup                   time.Duration
	server                  bool
	readBytes, writtenBytes atomic.Uint64
	lastRead, lastWrite     atomic.Int64
	owner                   *processOwner // protected by session.ownerMu
}

func (f *flow) Read(p []byte) (int, error) {
	n, err := f.tcp.Read(p)
	if n > 0 {
		f.readBytes.Add(uint64(n))
		f.lastRead.Store(time.Since(f.established).Nanoseconds())
	}
	return n, err
}

func (f *flow) Write(p []byte) (int, error) {
	n, err := f.tcp.Write(p)
	if n > 0 {
		f.writtenBytes.Add(uint64(n))
		f.lastWrite.Store(time.Since(f.established).Nanoseconds())
	}
	return n, err
}

func (s *session) forward(tcp *net.TCPConn, server bool, streams bundle, lanes []int, started time.Time) {
	if s == nil {
		streams.forward(tcp, tcp, server)
		return
	}
	now := time.Now()
	f := &flow{id: rand.Text(), tcp: tcp, streams: streams, lanes: lanes, established: now, setup: now.Sub(started), server: server}
	addr := tcp.LocalAddr()
	if server {
		addr = tcp.RemoteAddr()
	}
	port := addr.(*net.TCPAddr).Port
	s.mu.Lock()
	if s.flows[port] == nil {
		s.flows[port] = make(map[string]*flow)
	}
	s.flows[port][f.id] = f
	s.updateActive(port)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.flows[port], f.id)
		s.updateActive(port)
	}()
	streams.forward(tcp, f, server)
}

// Caller holds s.mu. The regular status poll only needs the count.
func (s *session) updateActive(port int) {
	v := s.state.Ports[port]
	v.Active = len(s.flows[port])
	if v.Active == 0 {
		delete(s.flows, port)
	}
	s.state.Ports[port] = v
}

type flowInfo struct {
	ID     string
	Source netip.AddrPort
	processOwner
	Lanes                       []int
	Established, LastActivity   int64 // Unix milliseconds, zero when no data yet
	DurationMS, SetupMS, IdleMS int64
	Upload, Download            uint64
}

func (f *flow) info(now time.Time) flowInfo {
	age := now.Sub(f.established)
	last := time.Duration(max(f.lastRead.Load(), f.lastWrite.Load()))
	src := f.tcp.RemoteAddr()
	up, down := f.readBytes.Load(), f.writtenBytes.Load()
	if f.server {
		src = f.tcp.LocalAddr()
		up, down = down, up
	}
	v := flowInfo{
		ID: f.id, Source: src.(*net.TCPAddr).AddrPort(), Lanes: f.lanes,
		Established: f.established.UnixMilli(), DurationMS: age.Milliseconds(),
		SetupMS: f.setup.Round(time.Millisecond).Milliseconds(), IdleMS: max(0, (age - last).Milliseconds()),
		Upload: up, Download: down,
	}
	if last > 0 {
		v.LastActivity = f.established.Add(last).UnixMilli()
	}
	if f.owner != nil {
		v.processOwner = *f.owner
	}
	return v
}

func (s *session) connections(port int) []flowInfo {
	// Keep OS lookups out of the forwarding and status locks. Concurrent
	// management tabs can share the per-connection results.
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	s.mu.Lock()
	active := make([]*flow, 0, len(s.flows[port]))
	for _, f := range s.flows[port] {
		active = append(active, f)
	}
	s.mu.Unlock()
	resolveOwners(active)
	now := time.Now()
	rows := make([]flowInfo, 0, len(active))
	for _, f := range active {
		rows = append(rows, f.info(now))
	}
	return rows
}

func (s *session) disconnect(port int, id string) error {
	s.mu.Lock()
	f := s.flows[port][id]
	s.mu.Unlock()
	if f == nil {
		return errors.New("该会话已结束。")
	}
	// A recycled TCP port or lane must never select a replacement session.
	f.streams.abort()
	f.tcp.Close()
	return nil
}
