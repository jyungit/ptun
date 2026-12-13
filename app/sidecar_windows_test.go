package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestSignalEndpoint(t *testing.T) {
	var s endpointStore
	query := func(path string, expected int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != expected {
			t.Fatalf("GET %s: got %d, expected %d", path, w.Code, expected)
		}
		if expected == 200 && w.Body.String() != "192.0.2.1:1234\n" {
			t.Fatal("wrong endpoint")
		}
	}
	query("/endpoint", 503)
	s.publish(netip.MustParseAddrPort("192.0.2.1:1234"))
	query("/endpoint", 200)
	query("/identity.json", 404)
	query("/endpoint?path=peer.cert", 404)
	s.refreshed = time.Now().Add(-time.Minute)
	query("/endpoint", 503)
}

func TestFRPCIntegration(t *testing.T) {
	if os.Getenv("FAST_PROXY_FRP_TEST") != "1" {
		t.Skip("requires frpc.exe and frps.exe next to test binary")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	check(err)
	bin := filepath.Dir(self)
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	t.Chdir(t.TempDir())
	write := func(name, body string) { check(os.WriteFile(name, []byte(body), 0600)) }
	a, err := readIdentity(true)
	check(err)
	check(os.Rename("identity.json", "a.json"))
	b, err := readIdentity(true)
	check(err)
	write("peer.cert", base64.StdEncoding.EncodeToString(a.Public))
	btc, err := tlsSettings(true)
	check(err)
	check(os.Rename("identity.json", "b.json"))
	check(os.Rename("a.json", "identity.json"))
	write("peer.cert", base64.StdEncoding.EncodeToString(b.Public))
	atc, err := tlsSettings(false)
	check(err)
	var ports []net.Listener
	for range 3 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		check(err)
		ports = append(ports, l)
	}
	p := func(i int) int { return ports[i].Addr().(*net.TCPAddr).Port }
	common := fmt.Sprintf("serverAddr = \"127.0.0.1\"\nserverPort = %d\nloginFailExit = false\nlog.level = \"error\"\n", p(0))
	secret := "secretKey = \"test-only-loopback\"\ntransport.useEncryption = true\n"
	write("s.toml", fmt.Sprintf("bindAddr = \"127.0.0.1\"\nbindPort = %d\nlog.level = \"error\"\n", p(0)))
	write("b.toml", common+"[[proxies]]\nname = \"lab\"\ntype = \"stcp\"\n"+secret+"localIP = \"127.0.0.1\"\n"+fmt.Sprintf("localPort = %d\n", p(1)))
	write("a.toml", common+"[[visitors]]\nname = \"visitor\"\ntype = \"stcp\"\nserverName = \"lab\"\n"+secret+"bindAddr = \"127.0.0.1\"\n"+fmt.Sprintf("bindPort = %d\n", p(2)))
	for _, l := range ports {
		l.Close()
	}
	ps := exec.CommandContext(ctx, filepath.Join(bin, "frps.exe"), "-c", "s.toml")
	ps.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	check(ps.Start())
	defer func() {
		if ps.ProcessState == nil {
			ps.Process.Kill()
			ps.Wait()
		}
	}()
	time.Sleep(400 * time.Millisecond)
	l, err := quic.ListenAddr("127.0.0.1:0", btc, config())
	check(err)
	defer l.Close()
	join := func() (*quic.Conn, *quic.Conn) {
		c, err := connect(ctx, atc)
		check(err)
		s, err := l.Accept(ctx)
		check(err)
		return c, s
	}
	// Run the real supervision code for B and A. Only A writes the shared
	// working directory's endpoint cache. Inject the loopback address for B.
	var c, s *quic.Conn
	err = withFRPC(ctx, btc, true, "b.toml", p(1), func(ctx context.Context, store *endpointStore) error {
		store.publish(l.Addr().(*net.UDPAddr).AddrPort())
		time.Sleep(400 * time.Millisecond)
		return withFRPC(ctx, atc, false, "a.toml", p(2), func(ctx context.Context, _ *endpointStore) error {
			await := func() {
				t.Helper()
				until := time.Now().Add(21 * time.Second)
				for time.Now().Before(until) && ctx.Err() == nil {
					raw, err := os.ReadFile("endpoint.txt")
					if err == nil && strings.TrimSpace(string(raw)) == l.Addr().String() {
						return
					}
					time.Sleep(100 * time.Millisecond)
				}
				t.Fatal("address did not refresh via managed frpc")
			}
			await()
			c, s = join()
			t.Log("initial STCP/mTLS lookup, QUIC connected", c.RemoteAddr())
			wrong := atc.Clone()
			wrong.Certificates = nil
			if _, err := lookupEndpoint(ctx, ports[2].Addr().String(), wrong); err == nil {
				t.Fatal("accepted missing certificate")
			}
			t.Log("unpaired client refused")
			c.CloseWithError(0, "")
			s.CloseWithError(0, "")
			other, err := quic.ListenAddr("127.0.0.1:0", btc, config())
			check(err)
			t.Cleanup(func() { other.Close() })
			l = other
			store.publish(l.Addr().(*net.UDPAddr).AddrPort())
			await()
			c, s = join()
			t.Log("new address discovered, QUIC reconnected", c.RemoteAddr())
			return nil
		})
	})
	check(err)
	check(ps.Process.Kill())
	_ = ps.Wait()
	for _, ln := range ports {
		probe, err := net.Listen("tcp4", ln.Addr().String())
		check(err)
		probe.Close()
	}
	defer c.CloseWithError(0, "")
	defer s.CloseWithError(0, "")
	cs, err := c.OpenStreamSync(ctx)
	check(err)
	_, err = cs.Write([]byte("ping"))
	check(err)
	ss, err := s.AcceptStream(ctx)
	check(err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(ss, buf)
	check(err)
	if string(buf) != "ping" {
		t.Fatal("mismatch")
	}
	_, err = ss.Write([]byte("pong"))
	check(err)
	_, err = io.ReadFull(cs, buf)
	check(err)
	if string(buf) != "pong" {
		t.Fatal("mismatch")
	}
	t.Log("both frpc children and frps stopped, new direct stream passed")
}

func TestChildRestart(t *testing.T) {
	if os.Getenv("FAST_PROXY_FRP_TEST") != "1" {
		t.Skip("requires frpc.exe next to test binary")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.toml")
	// Use a dedicated loopback listener that accepts no FRP sessions.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	source := fmt.Sprintf("serverAddr=\"127.0.0.1\"\nserverPort=%d\nloginFailExit=false\n", l.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bin := filepath.Join(filepath.Dir(self), "frpc.exe")
	p := frpcProcess{}
	cmd, job, err := p.start(ctx, bin, file)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); p.supervise(ctx, bin, file, cmd, job) }()
	defer func() { cancel(); <-stopped }()
	for i := range 2 {
		l.(*net.TCPListener).SetDeadline(time.Now().Add(8 * time.Second))
		conn, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		}
		conn.Close()
	}
	t.Log("child interruption recovered")
}
