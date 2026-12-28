package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestBrowserConnections(t *testing.T) {
	if os.Getenv("PTUN_BROWSER_TEST") != "1" {
		t.Skip("needs Chrome and tests/ui dependencies")
	}
	a, b, _, local := loopbackLanes(t, false)
	port := int(netip.MustParseAddrPort(local).Port())
	connect := func() net.Conn {
		c, err := net.DialTimeout("tcp4", local, time.Second)
		requireOK(t, err)
		t.Cleanup(func() { c.Close() })
		requireOK(t, c.SetDeadline(time.Now().Add(25*time.Second)))
		_, err = c.Write([]byte("echo"))
		requireOK(t, err)
		_, err = io.ReadFull(c, make([]byte, 5))
		requireOK(t, err)
		return c
	}
	first, second := connect(), connect()
	var target int
	for p := range b.snapshot().Ports {
		target = p
	}
	cfg := defaults()
	cfg.Mappings = []mapping{{Name: "Browser", Local: port, Target: target, Enabled: true}}
	cfg.Services = []mapping{{Name: "Echo", Target: target, Enabled: true}}
	start := func(role string, s *session) string {
		app := &application{dir: t.TempDir(), current: s}
		cfg.Role = role
		requireOK(t, saveSettings(app.dir, cfg))
		ui, err := startUI(app)
		requireOK(t, err)
		t.Cleanup(ui.close)
		return ui.url
	}
	input, err := json.Marshal(map[string]any{
		"a": start("A", a), "b": start("B", b), "source": first.LocalAddr().String(), "pid": os.Getpid(),
	})
	requireOK(t, err)
	_, file, _, _ := runtime.Caller(0)
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join(filepath.Dir(file), "..", "tests", "ui", "browser.cjs"), "connections")
	cmd.Stdin = bytes.NewReader(input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v %s", err, output)
	}
	if _, err := first.Read(make([]byte, 1)); err == nil {
		t.Fatal("selected session still open")
	}
	_, err = second.Write([]byte{21})
	requireOK(t, err)
	var data [1]byte
	_, err = io.ReadFull(second, data[:])
	requireOK(t, err)
	if data[0] != 21 {
		t.Fatal("other session corrupted")
	}
}
