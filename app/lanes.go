package main

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	heartbeatInterval = 3 * time.Second
	probeTimeout      = 2 * time.Second
	maxMisses         = 3
	joinGrace         = 75 * time.Millisecond

	// v3 streams start with a heartbeat, a readiness check followed by
	// a bundle header, or just the original bundle header (single lane).
	heartbeat byte = 0xfc
	prepare   byte = 0xfd
)

type lane struct {
	conn    *quic.Conn
	number  int // local slot, assigned before publishing the lane
	testing atomic.Bool
	legacy  bool
	rtt     atomic.Int64 // nanoseconds; negative while quarantined
}

func newLane(c *quic.Conn) *lane {
	proto := c.ConnectionState().TLS.NegotiatedProtocol
	l := &lane{conn: c, legacy: proto == "ptun/2" || proto == "fast-proxy/2"}
	l.rtt.Store(int64(c.ConnectionStats().LatestRTT))
	return l
}

func (l *lane) latency() (time.Duration, bool) {
	if l == nil || l.conn.Context().Err() != nil {
		return 0, false
	}
	rtt := time.Duration(l.rtt.Load())
	return rtt, rtt >= 0 && rtt < probeTimeout
}

// Each check has its own stream. A late response cannot satisfy a newer check.
// The v2 receiver resets an empty stream (invalid header) with code 1. That
// remote reset proves a round trip without dialing any shared service.
func (l *lane) probe(ctx context.Context, kind byte) (*quic.Stream, error) {
	s, err := l.conn.OpenStream()
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { bundle{s}.abort() })
	var ack [1]byte
	if l.legacy {
		err = s.Close()
		if err == nil {
			_, err = s.Read(ack[:])
			var reset *quic.StreamError
			if errors.As(err, &reset) && reset.Remote && reset.ErrorCode == 1 {
				err = nil
			} else if err == nil {
				err = errors.New("missing legacy probe reset")
			}
		}
	} else {
		err = s.TryWriteAll([]byte{kind})
		if err == nil && kind == heartbeat {
			err = s.Close()
		}
		if err == nil {
			_, err = io.ReadFull(s, ack[:])
			if err == nil && ack[0] != kind {
				err = errors.New("unexpected probe response")
			}
		}
	}
	if !stop() || ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		bundle{s}.abort()
		return nil, err
	}
	if kind == heartbeat {
		s.CancelRead(0)
		return nil, nil
	}
	if l.legacy {
		return l.conn.OpenStream()
	}
	return s, nil
}

// The two peers monitor independently. Keep this deadline independent of
// QUIC's PTO and smoothed RTT, which can include hours spent suspended.
func (l *lane) monitor(ctx context.Context, server bool) {
	tick := time.NewTicker(heartbeatInterval)
	defer tick.Stop()
	misses := 0
	last := l.conn.ConnectionStats().PacketsReceived
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.conn.Context().Done():
			return
		case <-tick.C:
		}
		rtt := time.Duration(-1)
		// v2 clients never accept streams initiated by B. Also avoid tearing
		// down live sessions when all the peer's stream credits are in use.
		passive := server && l.legacy
		if !passive {
			start := time.Now()
			check, cancel := context.WithTimeout(ctx, probeTimeout)
			_, err := l.probe(check, heartbeat)
			cancel()
			if err == nil {
				rtt = time.Since(start)
			} else {
				var full *quic.StreamLimitReachedError
				passive = errors.As(err, &full) || errors.Is(err, quic.ErrWouldBlock)
			}
		}
		stats := l.conn.ConnectionStats()
		if passive && stats.PacketsReceived != last {
			rtt = stats.LatestRTT
		}
		last = stats.PacketsReceived
		if rtt >= 0 && rtt < probeTimeout {
			misses = 0
			l.rtt.Store(int64(rtt))
			continue
		}
		misses++
		if passive && misses < maxMisses {
			continue // keep-alives can be six seconds apart
		}
		l.rtt.Store(-1)
		if misses >= maxMisses {
			l.conn.CloseWithError(1, "heartbeat timeout")
			return
		}
	}
}

// Only heartbeat streams may be initiated by B.
func answerHeartbeats(ctx context.Context, c *quic.Conn) {
	for {
		s, err := c.AcceptStream(ctx)
		if err != nil {
			return
		}
		s.SetReadDeadline(time.Now().Add(probeTimeout))
		var kind [1]byte
		if _, err := io.ReadFull(s, kind[:]); err != nil || kind[0] != heartbeat {
			bundle{s}.abort()
			continue
		}
		answerProbe(s, heartbeat)
	}
}

func answerProbe(s *quic.Stream, kind byte) bool {
	if err := s.TryWriteAll([]byte{kind}); err != nil {
		bundle{s}.abort()
		return false
	}
	if kind == heartbeat {
		s.Close()
		s.CancelRead(0)
		return false
	}
	return true
}

// Never announce the lane count until B has answered on the selected streams.
// The first ready lane sets a short grace period for its peers. Cancel losers
// before handing the bundle to the caller, preserving the rotated lane order.
func openBundle(ctx context.Context, lanes []*lane) (bundle, []int) {
	if len(lanes) == 0 {
		return nil, nil
	}
	if len(lanes) == 1 {
		s, err := lanes[0].conn.OpenStream()
		if err != nil {
			return nil, nil
		}
		return bundle{s}, []int{lanes[0].number}
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	type result struct {
		index  int
		stream *quic.Stream
	}
	results := make(chan result, len(lanes))
	for i, l := range lanes {
		go func() {
			stream, _ := l.probe(ctx, prepare)
			results <- result{i, stream}
		}()
	}
	streams := make(bundle, len(lanes))
	var grace *time.Timer
	for range lanes {
		r := <-results
		if r.stream != nil {
			streams[r.index] = r.stream
			if grace == nil {
				grace = time.AfterFunc(joinGrace, cancel)
				defer grace.Stop()
			}
		}
	}
	b := streams[:0]
	numbers := make([]int, 0, len(lanes))
	for i, s := range streams {
		if s == nil {
			continue
		}
		if _, ok := lanes[i].latency(); !ok {
			bundle{s}.abort()
			continue
		}
		b = append(b, s)
		numbers = append(numbers, lanes[i].number)
	}
	return b, numbers
}
