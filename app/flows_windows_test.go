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
	"strings"
	"testing"
	"time"
)

func TestConnectionDetails(t *testing.T) {
	a, b, _, local := loopbackLanes(t, false)
	port := int(netip.MustParseAddrPort(local).Port())
	app := &application{current: a, revision: 7}
	client := func() net.Conn {
		c, err := net.DialTimeout("tcp4", local, time.Second)
		requireOK(t, err)
		t.Cleanup(func() { c.Close() })
		requireOK(t, c.SetDeadline(time.Now().Add(5*time.Second)))
		var tag [1]byte
		_, err = io.ReadFull(c, tag[:])
		requireOK(t, err)
		if tag[0] != 33 {
			t.Fatal("wrong service")
		}
		return c
	}
	first, second := client(), client()
	echo := func(c net.Conn, payload []byte) {
		t.Helper()
		_, err := c.Write(payload)
		requireOK(t, err)
		got := make([]byte, len(payload))
		_, err = io.ReadFull(c, got)
		requireOK(t, err)
		if !bytes.Equal(got, payload) {
			t.Fatal("corrupt echo")
		}
	}
	data := bytes.Repeat([]byte("flow"), 16385)
	echo(first, data)
	if a.snapshot().Ports[port].Active != 2 {
		t.Fatal("missing sessions")
	}
	// No flow metadata in the normal status response.
	raw, err := json.Marshal(a.snapshot())
	requireOK(t, err)
	if bytes.Contains(raw, []byte(first.LocalAddr().String())) || bytes.Contains(raw, []byte("Process")) {
		t.Fatal("details leaked to status")
	}
	req := uiRequest{Action: "connections", Revision: 7, Port: port}
	resp, err := app.execute(req)
	requireOK(t, err)
	rows := resp.Data.([]flowInfo)
	if len(rows) != 2 || len(a.connections(port+1)) != 0 {
		t.Fatal("wrong port filter")
	}
	if rows[0].Source.String() != first.LocalAddr().String() {
		rows[0], rows[1] = rows[1], rows[0]
	}
	v := rows[0]
	if v.Source.String() != first.LocalAddr().String() || v.ID == "" || v.ID == rows[1].ID {
		t.Fatal("missing session identity", rows)
	}
	check := func(v flowInfo) {
		t.Helper()
		if v.Upload != uint64(len(data)) || v.Download != v.Upload+1 || v.LastActivity < v.Established || v.DurationMS < 0 || v.SetupMS < 0 || v.IdleMS < 0 {
			t.Fatal("invalid session measurements", v)
		}
		if v.PID != uint32(os.Getpid()) || !strings.EqualFold(v.Process, filepath.Base(os.Args[0])) {
			t.Fatalf("expected local test process, got %+v", v)
		}
		seen := map[int]bool{}
		for _, n := range v.Lanes {
			seen[n] = true
		}
		if !seen[1] || !seen[2] || !seen[3] || !seen[4] || len(v.Lanes) != 4 {
			t.Fatal("wrong lanes", v.Lanes)
		}
	}
	check(v)
	var target int
	for p := range b.snapshot().Ports {
		target = p
	}
	remote := b.connections(target)
	if len(remote) != 2 {
		t.Fatal("missing B session")
	}
	if remote[0].Upload == 0 {
		remote[0], remote[1] = remote[1], remote[0]
	}
	check(remote[0])
	encoded, err := json.Marshal(v)
	requireOK(t, err)
	if !bytes.Contains(encoded, []byte(`"PID":`)) || !bytes.Contains(encoded, []byte(`"Process":`)) {
		t.Fatal("missing owner fields")
	}
	req.Action = "disconnect"
	req.ID = v.ID
	req.Revision--
	if _, err := app.execute(req); err == nil {
		t.Fatal("stale request accepted")
	}
	req.Revision++
	req.Port++
	if _, err := app.execute(req); err == nil {
		t.Fatal("wrong port accepted")
	}
	req.Port--
	_, err = app.execute(req)
	requireOK(t, err)
	waitState(t, a, func(s status) bool { return s.Ports[port].Active == 1 })
	waitState(t, b, func(s status) bool { return s.Ports[target].Active == 1 })
	if _, err := app.execute(req); err == nil {
		t.Fatal("expired ID accepted")
	}
	if _, err := first.Read(make([]byte, 1)); err == nil {
		t.Fatal("first session still active")
	}
	echo(second, []byte("other connection still usable"))
	if a.snapshot().Paths != 4 || app.revision != 7 {
		t.Fatal("disconnect changed tunnel or configuration")
	}
	requireOK(t, b.disconnect(target, remote[1].ID))
	waitState(t, a, func(s status) bool { return s.Ports[port].Active == 0 })
	waitState(t, b, func(s status) bool { return s.Ports[target].Active == 0 })
	if len(a.connections(port)) != 0 || len(b.connections(target)) != 0 {
		t.Fatal("finished sessions retained")
	}
	echo(client(), []byte("new connection after disconnect"))
}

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
