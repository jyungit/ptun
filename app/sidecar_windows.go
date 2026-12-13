package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The only frpc owned by this instance is the child in its private job.
type frpcProcess struct {
	lookupOnly bool
	env        []string
	session    *session
	services   []sharedService
}

func (p frpcProcess) start(ctx context.Context, bin, file string) (*exec.Cmd, windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		windows.CloseHandle(job)
		return nil, 0, err
	}
	cmd := exec.CommandContext(ctx, bin, "-c", file)
	cmd.Dir = filepath.Dir(file)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stderr, cmd.Stdout = os.Stderr, os.Stderr
	if p.session != nil {
		cmd.Env = append(os.Environ(), p.env...)
		out := &frpLog{session: p.session}
		cmd.Stderr, cmd.Stdout = out, out
	}
	if err = cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, 0, err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, h)
		windows.CloseHandle(h)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		windows.CloseHandle(job)
		return nil, 0, err
	}
	log.Printf("frpc child pid=%d", cmd.Process.Pid)
	return cmd, job, nil
}

func (p frpcProcess) supervise(ctx context.Context, bin, file string, cmd *exec.Cmd, job windows.Handle) {
	delay := time.Second
	for {
		if cmd != nil {
			start := time.Now()
			err := cmd.Wait()
			windows.CloseHandle(job)
			if ctx.Err() != nil {
				return
			}
			p.session.setFRP("restart")
			if time.Since(start) > time.Minute {
				delay = time.Second
			}
			log.Printf("frpc exited (%v), retry in %s", err, delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(30*time.Second, delay*2)
		var err error
		cmd, job, err = p.start(ctx, bin, file)
		if err != nil && ctx.Err() == nil {
			log.Printf("frpc restart failed: %v", err)
		}
	}
}

type endpointStore struct {
	session   *session
	services  []sharedService
	mu        sync.RWMutex
	addr      netip.AddrPort
	refreshed time.Time
}

func (s *endpointStore) publish(a netip.AddrPort) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addr = a
	s.refreshed = time.Now()
}

func (s *endpointStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/services" && s.services != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.services)
		return
	}
	if r.URL.Path != "/endpoint" {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	a, ts := s.addr, s.refreshed
	s.mu.RUnlock()
	if !a.IsValid() || time.Since(ts) > 45*time.Second {
		http.Error(w, "mapping unavailable", http.StatusServiceUnavailable)
		return
	}
	fmt.Fprintln(w, a)
	s.session.exchanged(a)
}

// TLS runs end to end through STCP. The same paired certificates authenticate
// address updates and QUIC, even if a different program binds the visitor port.
func signalTLS(tc *tls.Config) *tls.Config {
	cfg := tc.Clone()
	cfg.NextProtos = []string{"http/1.1"}
	return cfg
}

func signalRequest(ctx context.Context, addr string, tc *tls.Config, path string) (*http.Response, error) {
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: signalTLS(tc), DisableKeepAlives: true},
		Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+addr+path, nil)
	if err != nil {
		return nil, err
	}
	return cl.Do(req)
}

func lookupEndpoint(ctx context.Context, addr string, tc *tls.Config) (netip.AddrPort, error) {
	res, err := signalRequest(ctx, addr, tc, "/endpoint")
	if err != nil {
		return netip.AddrPort{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return netip.AddrPort{}, fmt.Errorf("address query: %s", res.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65))
	if err != nil {
		return netip.AddrPort{}, err
	}
	ep, err := netip.ParseAddrPort(strings.TrimSpace(string(raw)))
	if len(raw) > 64 || err != nil || !ep.Addr().Is4() || ep.Port() == 0 || ep.Addr().IsUnspecified() || ep.Addr().IsMulticast() {
		return netip.AddrPort{}, errors.New("invalid IPv4 endpoint")
	}
	return ep, nil
}

func cacheEndpoint(ep netip.AddrPort) error {
	if err := os.WriteFile("endpoint.tmp", []byte(ep.String()+"\n"), 0600); err != nil {
		return err
	}
	return os.Rename("endpoint.tmp", "endpoint.txt")
}

func refreshEndpoint(ctx context.Context, addr string, tc *tls.Config, session *session) {
	var last netip.AddrPort
	failures := 0
	for ctx.Err() == nil {
		ep, err := lookupEndpoint(ctx, addr, tc)
		if err == nil && session != nil {
			session.exchanged(ep)
		} else if err == nil && ep != last {
			err = cacheEndpoint(ep)
			if err == nil {
				last = ep
				log.Printf("STCP updated B endpoint %s", ep)
			}
		}
		delay := 15 * time.Second
		if err != nil {
			failures++
			if failures == 3 || failures%20 == 0 {
				log.Printf("address update failed, retaining cached endpoint: %v", err)
			}
			delay = min(15*time.Second, time.Duration(failures)*time.Second)
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// Only enabled by -frpc-config. The existing SSH-based launcher remains usable.
func withFRPC(parent context.Context, tc *tls.Config, server bool, file string, port int, run func(context.Context, *endpointStore) error) error {
	return frpcProcess{}.run(parent, tc, server, file, port, run)
}

func (p frpcProcess) run(parent context.Context, tc *tls.Config, server bool, file string, port int, run func(context.Context, *endpointStore) error) error {
	if file == "" {
		return run(parent, nil)
	}
	if port < 1 || port > 65535 {
		return errors.New("invalid signal port")
	}
	cfg, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(cfg); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("missing frpc config %q", cfg)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	bin := filepath.Join(filepath.Dir(self), "frpc.exe")
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	store := &endpointStore{session: p.session, services: p.services}
	if server {
		l, err := net.Listen("tcp4", addr)
		if err != nil {
			return err
		}
		h := &http.Server{Handler: store, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
		defer h.Close()
		wg.Go(func() {
			if err := h.Serve(tls.NewListener(l, signalTLS(tc))); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("signal listener: %v", err)
				cancel()
			}
		})
	}
	cmd, job, err := p.start(ctx, bin, cfg)
	if err != nil {
		return fmt.Errorf("start sibling frpc.exe: %w", err)
	}
	wg.Go(func() { p.supervise(ctx, bin, cfg, cmd, job) })
	if !server && !p.lookupOnly {
		wg.Go(func() { refreshEndpoint(ctx, addr, tc, p.session) })
	}
	return run(ctx, store)
}
