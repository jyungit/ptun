package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestServiceCatalog(t *testing.T) {
	store := endpointStore{services: publishedServices([]mapping{
		{Name: "未共享", Local: 1234, Target: 7777},
		{Name: "文件服务", Local: 3456, Target: 8080, Enabled: true},
	})}
	for _, path := range []string{"/services", "/services?file=anything"} {
		res := httptest.NewRecorder()
		store.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if path != "/services" {
			if res.Code != 404 {
				t.Fatal("unexpected query accepted")
			}
			continue
		}
		if res.Code != 200 || strings.Contains(res.Body.String(), "Local") || strings.Contains(res.Body.String(), "7777") {
			t.Fatal("unexpected catalog fields")
		}
		list, err := decodeServices(res.Body)
		requireOK(t, err)
		if !reflect.DeepEqual(list, []sharedService{{Name: "文件服务", Target: 8080}}) {
			t.Fatal("catalog mismatch")
		}
	}
	for _, raw := range []string{"null", "{}", "[{\"Target\":0}]", "[{\"Target\":123},{\"Target\":123}]", "[{\"Target\":65536}]", strings.Repeat(" ", maxCatalogBytes) + "[]"} {
		if _, err := decodeServices(strings.NewReader(raw)); err == nil {
			t.Fatal("accepted invalid list")
		}
	}
	if !strings.Contains(page("test"), "v"+version) || strings.Contains(page("test"), "__PTUN_VERSION__") {
		t.Fatal("missing version")
	}
}

func TestCatalogIntegration(t *testing.T) {
	if os.Getenv("FAST_PROXY_FRP_TEST") != "1" {
		t.Skip("needs local FRP binaries")
	}
	c := defaults()
	c.Host, c.Port, c.Token, c.Pair = "127.0.0.1", freeTCP(t), "catalog-test", newPair()
	requireOK(t, c.check(true))
	localFRPS(t, c)
	p, q := echoService(t, 1), echoService(t, 2)
	bc := c
	bc.Role, bc.UDP = "B", 0
	bc.Services = []mapping{{Name: "开发", Target: p, Enabled: true}, {Name: "禁用", Target: 8888}, {Name: "文件", Target: q, Enabled: true}}
	b := makeSession()
	b.discover = func(ctx context.Context, tr *quic.Transport, update func(netip.AddrPort)) {
		update(netip.MustParseAddrPort(loopback(tr.Conn.LocalAddr().(*net.UDPAddr).Port)))
	}
	b.launch(t.TempDir(), bc)
	defer finish(t, b)
	waitState(t, b, func(v status) bool { return v.FRP == "ready" })
	a := &application{dir: t.TempDir()}
	defer a.close()
	query := func() {
		t.Helper()
		_, e := a.call("services", c)
		requireOK(t, e)
		select {
		case <-a.lookup.done:
		case <-time.After(12 * time.Second):
			t.Fatal("service query timeout")
		}
		got, e := a.call("servicesResult", settings{})
		requireOK(t, e)
		if !reflect.DeepEqual(got, publishedServices(bc.Services)) {
			t.Fatal("wrong service list")
		}
	}
	query()
	files, e := os.ReadDir(a.dir)
	requireOK(t, e)
	if len(files) != 0 || b.snapshot().Paths != 0 || b.snapshot().Exchanged {
		t.Fatal("idle lookup started tunnel, saved settings or left temporary files")
	}
	t.Log("idle visitor fetched enabled services and stopped without a tunnel")
	wrong := c
	wrong.Pair = newPair()
	requireOK(t, a.beginLookup(wrong))
	<-a.lookup.done
	if _, e := a.call("servicesResult", settings{}); e == nil {
		t.Fatal("unpaired visitor got a result")
	}
	requireOK(t, a.beginLookup(c))
	pending := a.lookup
	a.cancelLookup()
	select {
	case <-pending.done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not release temporary visitor")
	}
	_, e = a.call("start", c)
	requireOK(t, e)
	waitState(t, a.current, func(v status) bool { return v.Paths == c.Lanes })
	query()
	add := func(local, target int) error {
		_, e := a.call("map", settings{Mappings: []mapping{{Name: "服务", Local: local, Target: target}}})
		return e
	}
	first := freeTCP(t)
	requireOK(t, add(first, p))
	conn, e := net.DialTimeout("tcp4", loopback(first), time.Second)
	requireOK(t, e)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	tag := make([]byte, 1)
	_, e = io.ReadFull(conn, tag)
	requireOK(t, e)
	if tag[0] != 1 {
		t.Fatal("wrong service")
	}
	if err := add(p, q); err == nil {
		t.Fatal("occupied port not rejected")
	}
	query()
	second := freeTCP(t)
	requireOK(t, add(second, q))
	requireOK(t, verifyEcho(second, 2))
	_, e = conn.Write([]byte{99})
	requireOK(t, e)
	_, e = io.ReadFull(conn, tag)
	requireOK(t, e)
	if tag[0] != 99 {
		t.Fatal("existing stream was interrupted")
	}
	got, e := loadSettings(a.dir)
	requireOK(t, e)
	if len(got.Mappings) != 2 || got.Mappings[0].Local != first || got.Mappings[1].Local != second || len(got.Services) != 0 {
		t.Fatal("saved incorrect settings")
	}
	t.Log("connected lookup and live additions kept the original TCP stream open")
	finish(t, a.current)
	for _, port := range []int{first, second} {
		l, e := net.Listen("tcp4", loopback(port))
		requireOK(t, e)
		l.Close()
	}
}
