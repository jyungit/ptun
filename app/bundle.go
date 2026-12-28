package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// Only the primary stream carries uploads. All streams share one download.
// Each worker holds at most one out-of-order block. Reading the next block
// only after a write completes lets the faster paths take more work.
const maxLanes = 8
const blockSize = 16 * 1024
const (
	serviceOK byte = iota
	serviceDenied
	serviceUnavailable
)

type bundle []*quic.Stream

func (b bundle) abort() {
	for _, s := range b {
		if s != nil {
			s.CancelWrite(1)
			s.CancelRead(1)
		}
	}
}

func (b bundle) announce(target int) error {
	var header [21]byte
	header[0] = 0xfb
	rand.Read(header[1:17])
	header[17] = byte(len(b))
	be.PutUint16(header[19:], uint16(target))
	for i, s := range b {
		header[18] = byte(i)
		if err := s.TryWriteAll(header[:]); err != nil {
			return err
		}
		if i != 0 {
			s.Close()
		}
	}
	return nil
}

// The first byte on the primary return stream is the result of the
// server's allowlist check and TCP dial. It is never forwarded as payload.
func (b bundle) reply(code byte) error {
	b[0].SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := b[0].Write([]byte{code})
	b[0].SetWriteDeadline(time.Time{})
	if code != serviceOK {
		b[0].Close()
		b[0].CancelRead(1)
		b[1:].abort()
	}
	return err
}

func (b bundle) result() (byte, error) {
	var msg [1]byte
	b[0].SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err := io.ReadFull(b[0], msg[:])
	b[0].SetReadDeadline(time.Time{})
	return msg[0], err
}

type group struct {
	streams bundle
	lanes   []int
	count   int
	target  int
}
type groups struct {
	sync.Mutex
	pending map[[16]byte]*group
}

func (g *groups) join(ctx context.Context, s *quic.Stream, path *lane) *group {
	var h [21]byte
	s.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, err := io.ReadFull(s, h[:1])
	if err == nil && h[0] == speedStream {
		path.serveSpeed(ctx, s)
		return nil
	}
	if err == nil && (h[0] == heartbeat || h[0] == prepare) {
		if !answerProbe(s, h[0]) {
			return nil
		}
		_, err = io.ReadFull(s, h[:1])
	}
	if err == nil {
		_, err = io.ReadFull(s, h[1:])
	}
	s.SetReadDeadline(time.Time{})
	target := int(be.Uint16(h[19:]))
	if err != nil || h[0] != 0xfb || h[17] == 0 || h[17] > maxLanes || h[18] >= h[17] || target == 0 {
		bundle{s}.abort()
		return nil
	}
	id := [16]byte(h[1:17])
	g.Lock()
	defer g.Unlock()
	entry := g.pending[id]
	if entry == nil {
		entry = &group{streams: make(bundle, int(h[17])), lanes: make([]int, int(h[17])), target: target}
		g.pending[id] = entry
		time.AfterFunc(8*time.Second, func() {
			g.Lock()
			defer g.Unlock()
			if g.pending[id] == entry {
				delete(g.pending, id)
				entry.streams.abort()
			}
		})
	}
	if entry.target != target || len(entry.streams) != int(h[17]) || entry.streams[h[18]] != nil {
		bundle{s}.abort()
		return nil
	}
	entry.streams[h[18]] = s
	entry.lanes[h[18]] = path.number
	entry.count++
	if entry.count != len(entry.streams) {
		return nil
	}
	delete(g.pending, id)
	return entry
}

func (b bundle) send(src io.Reader) error {
	var lock sync.Mutex
	var seq uint64
	var end bool
	return b.parallel(func(s *quic.Stream) error {
		buf := make([]byte, blockSize+10)
		for {
			lock.Lock()
			if end {
				lock.Unlock()
				return s.Close()
			}
			n, err := src.Read(buf[10:])
			if n > 0 {
				be.PutUint64(buf, seq)
				be.PutUint16(buf[8:], uint16(n))
				seq++
			}
			if err != nil {
				end = true
			}
			lock.Unlock()
			if n > 0 {
				if _, e := s.Write(buf[:n+10]); e != nil {
					return e
				}
			}
			if err != nil && err != io.EOF {
				return err
			}
		}
	})
}

func (b bundle) parallel(worker func(*quic.Stream) error) error {
	done := make(chan error, len(b))
	for _, s := range b {
		go func() { done <- worker(s) }()
	}
	for range b {
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}

type frame struct {
	seq     uint64
	payload []byte
	release chan struct{}
	err     error
}

func (b bundle) receive(dst io.Writer) error {
	in := make(chan frame)
	stop := make(chan struct{})
	defer close(stop)
	for _, s := range b {
		go func() {
			buf := make([]byte, blockSize)
			var header [10]byte
			release := make(chan struct{}, 1)
			for {
				_, err := io.ReadFull(s, header[:])
				n := int(be.Uint16(header[8:]))
				if err == nil {
					if n == 0 || n > len(buf) {
						err = errors.New("invalid block")
					} else {
						_, err = io.ReadFull(s, buf[:n])
						if err == io.EOF {
							err = io.ErrUnexpectedEOF
						}
					}
				}
				if err != nil {
					select {
					case in <- frame{err: err}:
					case <-stop:
					}
					return
				}
				select {
				case in <- frame{be.Uint64(header[:]), buf[:n], release, nil}:
				case <-stop:
					return
				}
				select {
				case <-release:
				case <-stop:
					return
				}
			}
		}()
	}
	next := uint64(0)
	pending := make(map[uint64]frame, len(b))
	for active := len(b); active > 0; {
		f := <-in
		if f.err == io.EOF {
			active--
		} else if f.err != nil {
			return f.err
		} else {
			if _, exists := pending[f.seq]; exists || f.seq < next {
				return errors.New("out of order block")
			}
			pending[f.seq] = f
		}
		for {
			ready, ok := pending[next]
			if !ok {
				break
			}
			if _, err := dst.Write(ready.payload); err != nil {
				return err
			}
			ready.release <- struct{}{}
			delete(pending, next)
			next++
		}
		if active > 0 && len(pending) >= active {
			return errors.New("missing block")
		}
	}
	return nil
}

func (b bundle) forward(tcp *net.TCPConn, data io.ReadWriter, server bool) {
	defer tcp.Close()
	abort := func() { b.abort(); tcp.Close() }
	done := make(chan struct{})
	go func() {
		defer close(done)
		var err error
		if server {
			err = b.send(data)
		} else {
			_, err = io.Copy(b[0], data)
			if err == nil {
				err = b[0].Close()
			}
		}
		if err != nil {
			abort()
		}
	}()
	var err error
	if server {
		_, err = io.Copy(data, b[0])
	} else {
		err = b.receive(data)
	}
	if err != nil {
		abort()
	} else {
		tcp.CloseWrite()
	}
	<-done
}
