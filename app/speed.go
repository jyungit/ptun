package main

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// ptun/4: A opens one stream per lane and direction. B sends either
// download payload or periodic big-endian uint64 upload receipts. FIN
// terminates the payload and the final receipt, resets invalidate a run.
const (
	speedStream   byte = 0xfa
	speedDownload byte = 1
	speedUpload   byte = 2
	speedDuration      = 5 * time.Second
	speedTimeout       = 12 * time.Second
)

type speedLane struct {
	Number           int
	Download, Upload uint64 // bytes received, excluding receipts and QUIC overhead
}
type speedResult struct {
	Phase                string
	Error                string
	Lanes                []speedLane
	DownloadMS, UploadMS int64
}

func sendSpeed(s *quic.Stream) error {
	var buf [64 << 10]byte
	until := time.Now().Add(speedDuration)
	s.SetWriteDeadline(until)
	for time.Now().Before(until) {
		if _, err := s.Write(buf[:]); err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			return err
		}
	}
	s.SetWriteDeadline(time.Time{})
	return s.Close()
}

func receiveSpeed(s *quic.Stream, total *atomic.Uint64, report bool) error {
	var buf [64 << 10]byte
	var receipt [8]byte
	last := time.Now()
	for {
		n, err := s.Read(buf[:])
		count := total.Add(uint64(n))
		if err != nil && err != io.EOF {
			return err
		}
		if report && (err == io.EOF || time.Since(last) >= 200*time.Millisecond) {
			be.PutUint64(receipt[:], count)
			if _, e := s.Write(receipt[:]); e != nil {
				return e
			}
			last = time.Now()
		}
		if err == io.EOF {
			if count == 0 {
				return io.ErrUnexpectedEOF
			}
			if report {
				return s.Close()
			}
			return nil
		}
	}
}

func (l *lane) supportsSpeed() bool {
	return l.conn.ConnectionState().TLS.NegotiatedProtocol == "ptun/4"
}

func (l *lane) serveSpeed(ctx context.Context, s *quic.Stream) {
	abort := func() { bundle{s}.abort() }
	if !l.supportsSpeed() || !l.testing.CompareAndSwap(false, true) {
		abort()
		return
	}
	defer l.testing.Store(false)
	defer context.AfterFunc(ctx, abort)()
	s.SetDeadline(time.Now().Add(speedTimeout))
	var dir [1]byte
	if _, err := io.ReadFull(s, dir[:]); err != nil {
		abort()
		return
	}
	var err error
	switch dir[0] {
	case speedDownload:
		s.CancelRead(0)
		err = sendSpeed(s)
	case speedUpload:
		err = receiveSpeed(s, new(atomic.Uint64), true)
	default:
		abort()
		return
	}
	if err != nil {
		abort()
	}
}

func measureLane(ctx context.Context, l *lane, dir byte, total *atomic.Uint64) (err error) {
	s, err := l.conn.OpenStream()
	if err != nil {
		return err
	}
	abort := func() { bundle{s}.abort() }
	defer context.AfterFunc(ctx, abort)()
	defer func() {
		if err != nil {
			abort()
		}
	}()
	s.SetDeadline(time.Now().Add(speedTimeout))
	if _, err = s.Write([]byte{speedStream, dir}); err != nil {
		return err
	}
	if dir == speedDownload {
		if err = s.Close(); err != nil {
			return err
		}
		return receiveSpeed(s, total, false)
	}
	// Read receipts while sending so only bytes delivered to B are counted.
	sent := make(chan error, 1)
	go func() {
		e := sendSpeed(s)
		if e != nil {
			abort()
		}
		sent <- e
	}()
	var receipt [8]byte
	for {
		_, err = io.ReadFull(s, receipt[:])
		if err != nil {
			break
		}
		total.Store(be.Uint64(receipt[:]))
	}
	if err != io.EOF || total.Load() == 0 {
		abort()
		<-sent
		return io.ErrUnexpectedEOF
	}
	return <-sent
}

func (s *session) controlSpeed(start bool, limit int) error {
	if s == nil {
		return errors.New("请先建立直连")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !start {
		if s.cancelSpeed != nil {
			s.cancelSpeed()
		}
		return nil
	}
	if s.cancelSpeed != nil {
		return errors.New("正在测速，请等待完成")
	}
	if s.clientCtx == nil || !s.state.Running || s.state.Stopping {
		return errors.New("请在 A 端建立直连后测速")
	}
	if limit < 0 || limit > maxLanes {
		return errors.New("无效的测速路数")
	}
	var paths []*lane
	result := &speedResult{Phase: "download"}
	for _, slot := range s.lanes {
		l := slot.active
		if _, ok := l.latency(); !ok {
			continue
		}
		if !l.supportsSpeed() {
			return errors.New("对端不支持测速，请将两端升级至 v0.2.0 或更高版本")
		}
		paths = append(paths, l)
		result.Lanes = append(result.Lanes, speedLane{Number: l.number})
		if len(paths) == limit {
			break
		}
	}
	if len(paths) == 0 || len(paths) < limit {
		return errors.New("健康线路不足，请减少测速路数或等待重连")
	}
	ctx, cancel := context.WithCancel(s.clientCtx)
	s.cancelSpeed = cancel
	s.state.Speed = result
	go func() {
		defer cancel()
		err := s.speedPhase(ctx, paths, speedDownload)
		if err == nil && ctx.Err() == nil {
			err = s.speedPhase(ctx, paths, speedUpload)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancelSpeed = nil
		switch {
		case ctx.Err() != nil:
			result.Phase = "cancelled"
		case err != nil:
			result.Phase = "failed"
			result.Error = "测速中断，请检查直连线路后重试。"
		default:
			result.Phase = "done"
		}
	}()
	return nil
}

func (s *session) speedPhase(parent context.Context, paths []*lane, dir byte) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	counts := make([]atomic.Uint64, len(paths))
	started := time.Now()
	publish := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		v := s.state.Speed
		ms := max(1, time.Since(started).Milliseconds())
		if dir == speedDownload {
			v.DownloadMS = ms
		} else {
			v.Phase = "upload"
			v.UploadMS = ms
		}
		for i := range counts {
			if dir == speedDownload {
				v.Lanes[i].Download = counts[i].Load()
			} else {
				v.Lanes[i].Upload = counts[i].Load()
			}
		}
	}
	publish()
	var wg sync.WaitGroup
	errs := make(chan error, len(paths))
	for i, l := range paths {
		wg.Go(func() {
			err := measureLane(ctx, l, dir, &counts[i])
			if err != nil {
				cancel()
			}
			errs <- err
		})
	}
	defer wg.Wait()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for left := len(paths); left > 0; {
		select {
		case err := <-errs:
			if err != nil {
				return err
			}
			left--
		case <-tick.C:
			publish()
		}
	}
	publish()
	return nil
}
