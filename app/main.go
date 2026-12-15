package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quic-go/quic-go"
)

func main() {
	if len(os.Args) == 1 {
		desktop()
		return
	}
	if os.Args[1] == "--version" || os.Args[1] == "-version" {
		fmt.Println("ptun v" + version)
		return
	}
	server := flag.Bool("server", false, "run on B")
	initKey := flag.Bool("init", false, "create identity if missing and export public certificate")
	router := flag.String("router", "192.168.101.1", "B NAT-PMP gateway")
	port := flag.Int("port", 15173, "local TCP port")
	allowLAN := flag.Bool("allow-lan", false, "listen on all IPv4 interfaces for the A TCP port")
	parallel := flag.Int("lanes", 4, "QUIC connections (1-8)")
	target := flag.Int("target", 5173, "B service port")
	frpcConfig := flag.String("frpc-config", "", "manage sibling frpc.exe with a dedicated STCP config")
	signalPort := flag.Int("signal-port", 45174, "loopback TCP port for address exchange via STCP")
	flag.Parse()
	if *port < 1 || *port > 65535 {
		log.Fatal("invalid port")
	}
	opts := defaults()
	opts.Lanes, opts.Router = *parallel, *router
	if *target < 1 || *target > 65535 || opts.Lanes < 1 || opts.Lanes > maxLanes {
		log.Fatal("invalid target or lanes")
	}
	opts.Mappings = []mapping{{Local: *port, Target: *target, Enabled: true, AllowLAN: !*server && *allowLAN}}
	if *server {
		opts.Role = "B"
		opts.Services = opts.Mappings
	}
	if *initKey {
		id, err := readIdentity(true)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(base64.StdEncoding.EncodeToString(id.Public))
		return
	}
	tc, err := tlsSettings(*server)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = withFRPC(ctx, tc, *server, *frpcConfig, *signalPort, func(ctx context.Context, store *endpointStore) error {
		if *server {
			return serve(ctx, tc, opts, store, nil)
		}
		return client(ctx, tc, opts, nil)
	})
	if err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func transport(port int) (*quic.Transport, error) {
	u, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		return nil, err
	}
	_ = u.SetReadBuffer(8 << 20)
	_ = u.SetWriteBuffer(8 << 20)
	return &quic.Transport{Conn: u}, nil
}

func config() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout: 5 * time.Second, MaxIdleTimeout: 25 * time.Second, KeepAlivePeriod: 6 * time.Second,
		InitialStreamReceiveWindow: 2 << 20, MaxStreamReceiveWindow: 16 << 20,
		InitialConnectionReceiveWindow: 8 << 20, MaxConnectionReceiveWindow: 64 << 20,
		MaxIncomingStreams: 512, MaxIncomingUniStreams: -1,
	}
}

func serve(ctx context.Context, tc *tls.Config, opts settings, store *endpointStore, sess *session) error {
	g := groups{pending: make(map[[16]byte]*group)}
	allowed := make(map[int]bool)
	for _, m := range opts.active() {
		allowed[m.Target] = true
	}
	t, err := transport(opts.UDP)
	if err != nil {
		return fmt.Errorf("无法监听 UDP %d，请检查端口占用或在高级设置中更换端口。%w", opts.UDP, err)
	}
	defer t.Conn.Close()
	defer t.Close()
	l, err := t.Listen(tc, config())
	if err != nil {
		return err
	}
	defer l.Close()
	lifetime, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	if opts.Router != "" {
		ready := make(chan struct{})
		wg.Go(func() { maintainLease(lifetime, opts.Router, uint16(opts.UDP), ready, sess) })
		<-ready
	}
	var prev netip.AddrPort
	find := discover
	if sess != nil && sess.discover != nil {
		find = sess.discover
	}
	wg.Go(func() {
		find(lifetime, t, func(addr netip.AddrPort) {
			if addr != prev {
				log.Printf("B endpoint %s", addr)
				prev = addr
			}
			if store != nil {
				store.publish(addr)
			}
			if sess != nil {
				sess.mapped()
				return
			}
			if err := cacheEndpoint(addr); err != nil {
				log.Print(err)
			}
		})
	})
	for {
		c, err := l.Accept(ctx)
		if err != nil {
			return err
		}
		log.Printf("authenticated A %s", c.RemoteAddr())
		path := newLane(c)
		index := sess.track(path, -1)
		wg.Go(func() { path.monitor(lifetime, true) })
		wg.Go(func() {
			defer c.CloseWithError(0, "shutdown")
			defer sess.untrack(index)
			for {
				s, err := c.AcceptStream(lifetime)
				if err != nil {
					return
				}
				wg.Go(func() {
					group := g.join(s, index+1)
					if group == nil {
						return
					}
					b, port := group.streams, group.target
					if !allowed[port] {
						_ = b.reply(serviceDenied)
						return
					}
					target := loopback(port)
					started := time.Now()
					d := net.Dialer{Timeout: 5 * time.Second}
					tcp, err := d.DialContext(lifetime, "tcp4", target)
					if err != nil {
						_ = b.reply(serviceUnavailable)
						sess.serviceResult(port, serviceUnavailable)
						log.Print(err)
						return
					}
					sess.serviceResult(port, serviceOK)
					if err := b.reply(serviceOK); err != nil {
						tcp.Close()
						b.abort()
						return
					}
					defer context.AfterFunc(lifetime, func() { tcp.Close() })()
					sess.forward(tcp.(*net.TCPConn), true, b, group.lanes, started)
				})
			}
		})
	}
}

func bindLocal(ctx context.Context, m mapping) (*net.TCPListener, error) {
	local := loopback(m.Local)
	var lc net.ListenConfig
	if m.AllowLAN {
		local = fmt.Sprintf("0.0.0.0:%d", m.Local)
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
	l, err := lc.Listen(ctx, "tcp4", local)
	if err != nil {
		return nil, fmt.Errorf("无法监听 %s，请检查端口占用或更换本地端口。%w", local, err)
	}
	return l.(*net.TCPListener), nil
}

func client(ctx context.Context, tc *tls.Config, opts settings, sess *session) error {
	// Bind the full set before starting workers. A conflict rolls back every
	// earlier bind and never leaves a partially running configuration.
	rules := opts.active()
	if opts.Lanes < 1 || opts.Lanes > maxLanes {
		return errors.New("QUIC 路数超出范围")
	}
	var listeners []*net.TCPListener
	closeAll := func() {
		for _, l := range listeners {
			l.Close()
		}
	}
	ctx, cancel := context.WithCancelCause(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer closeAll()
	defer cancel(nil)
	for _, m := range rules {
		l, err := bindLocal(ctx, m)
		if err != nil {
			return err
		}
		listeners = append(listeners, l)
	}
	pool := sess
	if pool == nil {
		pool = makeSession()
	}
	pool.mu.Lock()
	pool.lanes = make([]laneSlot, opts.Lanes)
	for i := range pool.lanes {
		pool.lanes[i].waiting = "connecting"
	}
	pool.mu.Unlock()
	var next atomic.Uint32
	for i := range opts.Lanes {
		wg.Go(func() {
			for ctx.Err() == nil {
				var conn *quic.Conn
				var err error
				if sess != nil {
					conn, err = sess.dial(ctx, tc)
				} else {
					conn, err = connect(ctx, tc)
				}
				if err != nil {
					if i == 0 {
						log.Printf("offline: %v", err)
					}
					select {
					case <-time.After(3 * time.Second):
					case <-ctx.Done():
						return
					}
					continue
				}
				path := newLane(conn)
				pool.track(path, i)
				if !path.legacy {
					wg.Go(func() { answerHeartbeats(ctx, conn) })
				}
				log.Printf("DIRECT %s -> %s (QUIC, TLS 1.3)", conn.LocalAddr(), conn.RemoteAddr())
				path.monitor(ctx, false)
				pool.untrack(i)
				if ctx.Err() != nil {
					conn.CloseWithError(0, "shutdown")
					return
				}
				log.Printf("connection lost: %v", context.Cause(conn.Context()))
			}
		})
	}
	startListener := func(l *net.TCPListener, m mapping) {
		wg.Go(func() {
			for {
				tcp, err := l.AcceptTCP()
				if err != nil {
					cancel(err)
					return
				}
				started := time.Now()
				wg.Go(func() {
					defer tcp.Close()
					defer context.AfterFunc(ctx, func() { tcp.Close() })()
					b, numbers := openBundle(ctx, pool.available(int(next.Add(1))))
					if len(b) == 0 || b.announce(m.Target) != nil {
						b.abort()
						return
					}
					code, err := b.result()
					if err == nil {
						sess.serviceResult(m.Local, code)
					}
					if err != nil || code != serviceOK {
						b.abort()
						return
					}
					sess.forward(tcp, false, b, numbers, started)
				})
			}
		})
	}
	for i, l := range listeners {
		startListener(l, rules[i])
	}
	if sess != nil {
		// Unregister before closing listeners or waiting on the worker group.
		// Existing TCP sessions and QUIC paths are untouched by a new mapping.
		sess.mu.Lock()
		sess.addListener = func(dir string, m mapping) (settings, error) {
			if ctx.Err() != nil {
				return settings{}, errors.New("隧道正在停止")
			}
			next := opts
			next.Mappings = append(slices.Clone(opts.Mappings), m)
			if err := checkRules(next.Mappings, false); err != nil {
				return settings{}, err
			}
			l, err := bindLocal(ctx, m)
			if err != nil {
				return settings{}, err
			}
			if err = saveSettings(dir, next); err != nil {
				l.Close()
				return settings{}, errors.New("保存失败，已释放新端口")
			}
			listeners = append(listeners, l)
			opts = next
			startListener(l, m)
			return next, nil
		}
		sess.mu.Unlock()
		defer func() { sess.mu.Lock(); sess.addListener = nil; sess.mu.Unlock() }()
	}
	<-ctx.Done()
	return context.Cause(ctx)
}

func connect(ctx context.Context, tc *tls.Config) (*quic.Conn, error) {
	raw, err := os.ReadFile("endpoint.txt")
	if err != nil {
		return nil, err
	}
	ep, err := netip.ParseAddrPort(strings.TrimSpace(string(raw)))
	if err != nil || !ep.Addr().Is4() || ep.Port() == 0 {
		return nil, errors.New("invalid endpoint.txt")
	}
	return quic.DialAddr(ctx, ep.String(), tc, config())
}
