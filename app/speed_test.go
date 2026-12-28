package main

import (
	"os"
	"testing"
)

func TestSpeed(t *testing.T) {
	a, b, _, addr := loopbackLanes(t, false)
	app := application{current: a, revision: 1}
	request := uiRequest{Action: "speedStart", Config: settings{Lanes: 2}}
	if _, err := app.execute(request); err == nil {
		t.Fatal("stale tab started test")
	}
	if b.controlSpeed(true, 1) == nil || a.controlSpeed(true, 5) == nil {
		t.Fatal("invalid speed test accepted")
	}
	request.Revision = 1
	_, err := app.execute(request)
	requireOK(t, err)
	if _, err = app.execute(request); err == nil {
		t.Fatal("duplicate start")
	}
	waitState(t, a, func(v status) bool { return v.Speed.Lanes[0].Download > 0 })
	requireOK(t, verifyEcho(addr, 33))
	waitState(t, a, func(v status) bool { return v.Speed.Phase == "done" || v.Speed.Phase == "failed" })
	v := a.snapshot().Speed
	if v.Phase != "done" || len(v.Lanes) != 2 || v.DownloadMS < 4900 || v.UploadMS < 4900 {
		t.Fatalf("incomplete result %+v", v)
	}
	for _, row := range v.Lanes {
		if row.Download == 0 || row.Upload == 0 {
			t.Fatalf("no payload %+v", row)
		}
	}
	t.Logf("loopback result %+v", v)
	request.Config.Lanes = 0
	_, err = app.execute(request)
	requireOK(t, err)
	waitState(t, a, func(v status) bool { return v.Speed.Lanes[0].Download > 0 })
	request.Action = "speedCancel"
	_, err = app.execute(request)
	requireOK(t, err)
	waitState(t, a, func(v status) bool { return v.Speed.Phase == "cancelled" })
	if len(a.snapshot().Speed.Lanes) != 4 {
		t.Fatal("all paths not selected")
	}
	requireOK(t, verifyEcho(addr, 33))
}

func TestSpeedLegacy(t *testing.T) {
	a, _, _, addr := loopbackLanes(t, true)
	if a.controlSpeed(true, 0) == nil {
		t.Fatal("legacy test accepted")
	}
	requireOK(t, verifyEcho(addr, 33))
}

func TestSpeedWithoutPorts(t *testing.T) {
	if os.Getenv("FAST_PROXY_FRP_TEST") != "1" {
		t.Skip("requires local frpc/frps")
	}
	c := defaults()
	c.Host, c.Port, c.Token, c.Pair = "127.0.0.1", freeTCP(t), "loopback", newPair()
	requireOK(t, c.check(true))
	localFRPS(t, c)
	bc := c
	bc.Role = "B"
	requireOK(t, bc.check(true))
	bc.UDP = 0
	b := makeSession()
	b.discover = publishLoopback
	b.launch(t.TempDir(), bc)
	defer finish(t, b)
	waitState(t, b, func(v status) bool { return v.FRP == "ready" })
	a := makeSession()
	a.launch(t.TempDir(), c)
	defer finish(t, a)
	waitState(t, a, func(v status) bool { return v.Paths == c.Lanes })
	requireOK(t, a.controlSpeed(true, 1))
	waitState(t, a, func(v status) bool { return v.Speed.Phase == "done" || v.Speed.Phase == "failed" })
	state := a.snapshot()
	if state.Speed.Phase != "done" || len(state.Speed.Lanes) != 1 || len(state.Ports) != 0 || len(b.snapshot().Ports) != 0 {
		t.Fatalf("speed only: %+v", state.Speed)
	}
	requireOK(t, a.controlSpeed(true, 0))
	waitState(t, a, func(v status) bool { return v.Speed.Lanes[0].Download > 0 })
	finish(t, a)
	waitState(t, a, func(v status) bool { return v.Speed.Phase == "cancelled" })
}
