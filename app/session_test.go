package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func TestPairAndProtection(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := defaults()
	c.Pair = newPair()
	c.Token = "test | token = {{ .Envs.TEST }} \\\" 中文"
	c.Host = "localhost"
	c.Mappings = []mapping{{Name: "测试", Local: 15173, Target: 5173, Enabled: true}}
	requireOK(t, c.check(true))
	key, err := parsePair(strings.ToLower(c.Pair))
	requireOK(t, err)
	if _, err = parsePair(c.Pair[:len(c.Pair)-1]); err == nil {
		t.Fatal("short code accepted")
	}
	if _, err = parsePair(c.Pair[:len(c.Pair)-2] + "00"); err == nil {
		t.Fatal("corrupt code accepted")
	}
	second, err := parsePair(newPair())
	requireOK(t, err)
	other, err := second.tlsConfig(false)
	requireOK(t, err)
	s, err := key.tlsConfig(true)
	requireOK(t, err)
	a, err := key.tlsConfig(false)
	requireOK(t, err)
	_, err = s.Certificates[0].Leaf.Verify(x509.VerifyOptions{Roots: a.RootCAs, DNSName: a.ServerName})
	requireOK(t, err)
	if _, err = s.Certificates[0].Leaf.Verify(x509.VerifyOptions{Roots: other.RootCAs, DNSName: other.ServerName}); err == nil {
		t.Fatal("unpaired server accepted")
	}
	if _, err = other.Certificates[0].Leaf.Verify(x509.VerifyOptions{Roots: s.ClientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Fatal("unpaired client accepted")
	}
	dir := t.TempDir()
	requireOK(t, saveSettings(dir, c))
	got, err := loadSettings(dir)
	requireOK(t, err)
	if !reflect.DeepEqual(got, c) {
		t.Fatal("settings were not restored")
	}
	raw, err := os.ReadFile(filepath.Join(dir, profileName))
	requireOK(t, err)
	tmpl, _ := sidecarConfig(c, key, 45174)
	for _, secret := range []string{c.Pair, "test | token"} {
		if strings.Contains(tmpl, secret) || bytes.Contains(raw, []byte(secret)) {
			t.Fatal("secret in template or settings")
		}
	}
	c.Token = "updated"
	requireOK(t, saveSettings(dir, c))
	got, err = loadSettings(dir)
	requireOK(t, err)
	if got.Token != c.Token || got.Pair != c.Pair {
		t.Fatal("token update failed")
	}
	c.Host = "{{ .Envs.BAD }}"
	if c.check(true) == nil {
		t.Fatal("invalid host accepted")
	}
}
func freeTCP(t *testing.T) int {
	l, e := net.Listen("tcp4", loopback(0))
	requireOK(t, e)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func localFRPS(t *testing.T, c settings) {
	t.Helper()
	self, err := os.Executable()
	requireOK(t, err)
	file := filepath.Join(t.TempDir(), "server.toml")
	source := fmt.Sprintf("bindAddr=\"127.0.0.1\"\nbindPort=%d\nlog.level=\"error\"\nauth.token={{ .Envs.TEST_FRPS_VALUE }}\n", c.Port)
	requireOK(t, os.WriteFile(file, []byte(source), 0600))
	cmd := exec.CommandContext(t.Context(), filepath.Join(filepath.Dir(self), "frps"+exeSuffix), "-c", file)
	cmd.Env = append(os.Environ(), fmt.Sprintf("TEST_FRPS_VALUE=%q", c.Token))
	configureChild(cmd)
	requireOK(t, cmd.Start())
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	time.Sleep(400 * time.Millisecond)
}
func waitState(t *testing.T, s *session, ok func(status) bool) {
	t.Helper()
	until := time.Now().Add(25 * time.Second)
	for time.Now().Before(until) {
		state := s.snapshot()
		if ok(state) {
			return
		}
		if state.Error != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("unexpected session state", s.snapshot().Events)
}
func finish(t *testing.T, s *session) {
	t.Helper()
	s.stop()
	select {
	case <-s.done:
	case <-time.After(6 * time.Second):
		t.Fatal("session shutdown timed out")
	}
}
func TestDesktopTunnel(t *testing.T) {
	live := os.Getenv("PTUN_TEST_HOST") != ""
	if !live && os.Getenv("FAST_PROXY_FRP_TEST") != "1" {
		t.Skip("opt-in desktop integration")
	}
	c := defaults()
	c.Pair = newPair()
	local := freeTCP(t)
	c.Mappings = []mapping{{Local: local, Target: 5173, Enabled: true}}
	if live {
		c.Host, c.Token = os.Getenv("PTUN_TEST_HOST"), os.Getenv("PTUN_TEST_TOKEN")
		requireOK(t, c.check(true))
	} else {
		c.Host, c.Port, c.Token = "127.0.0.1", freeTCP(t), "local-only test = \" 中文 \\ {{ .Envs.TEST }}"
		localFRPS(t, c)
		bad := c
		bad.Token = "invalid-local-test"
		probe := makeSession()
		probe.launch(t.TempDir(), bad)
		func() {
			defer finish(t, probe)
			waitState(t, probe, func(v status) bool { return v.FRP == "auth" })
		}()
		t.Log("local token rejection shown correctly")
	}
	target, e := net.Listen("tcp4", loopback(0))
	requireOK(t, e)
	defer target.Close()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	bc := c
	bc.Role = "B"
	bc.UDP = 0
	c.Mappings[0].Target = target.Addr().(*net.TCPAddr).Port
	bc.Services = []mapping{{Target: c.Mappings[0].Target, Enabled: true}}
	b := makeSession()
	b.discover = publishLoopback
	bd, ad := t.TempDir(), t.TempDir()
	b.launch(bd, bc)
	defer finish(t, b)
	waitState(t, b, func(v status) bool { return v.FRP == "ready" })
	t.Log("B authenticated, STCP provider ready")
	a := makeSession()
	a.launch(ad, c)
	defer finish(t, a)
	waitState(t, a, func(v status) bool { return v.FRP == "ready" && v.Exchanged && v.Paths == c.Lanes })
	waitState(t, b, func(v status) bool { return v.Exchanged && v.Paths == c.Lanes })
	t.Log("A authenticated, mTLS address exchange and loopback QUIC paths established")
	conn, e := net.DialTimeout("tcp4", loopback(local), 3*time.Second)
	requireOK(t, e)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	buf := make([]byte, 4<<20)
	rand.Read(buf)
	res := make([]byte, len(buf))
	done := make(chan error, 1)
	go func() { _, e := conn.Write(buf); done <- e }()
	_, e = io.ReadFull(conn, res)
	requireOK(t, e)
	requireOK(t, <-done)
	if !bytes.Equal(buf, res) {
		t.Fatal("payload mismatch")
	}
	t.Log("4 MiB full duplex TCP echo matched, QUIC rx/tx counters", a.snapshot().Received, a.snapshot().Sent)
	// Stop with an open stream. No child, listener or temporary config may survive.
	finish(t, a)
	finish(t, b)
	l, e := net.Listen("tcp4", loopback(local))
	requireOK(t, e)
	l.Close()
	for _, d := range []string{ad, bd} {
		files, e := os.ReadDir(d)
		requireOK(t, e)
		if len(files) > 0 {
			t.Fatal("leftover runtime settings")
		}
	}
	t.Log("child processes stopped and local port released")
}

func publishLoopback(ctx context.Context, tr *quic.Transport, update func(netip.AddrPort)) {
	ep := netip.MustParseAddrPort(loopback(tr.Conn.LocalAddr().(*net.UDPAddr).Port))
	for ctx.Err() == nil {
		update(ep)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}
