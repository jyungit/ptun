package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBrowserManagement(t *testing.T) {
	app := &application{dir: t.TempDir()}
	defer app.close()
	ui, err := startUI(app)
	requireOK(t, err)
	defer ui.close()
	origin, token, _ := strings.Cut(ui.url, "/#")
	if !strings.HasPrefix(origin, "http://127.0.0.1:") || token == "" {
		t.Fatal("expected a local launch URL")
	}
	res, err := http.Get(origin)
	requireOK(t, err)
	page, err := io.ReadAll(res.Body)
	res.Body.Close()
	requireOK(t, err)
	if res.StatusCode != 200 || !bytes.Contains(page, []byte("/app.js")) || !bytes.Contains(page, []byte("v"+version)) || bytes.Contains(page, []byte(token)) {
		t.Fatal("incorrect management page")
	}
	post := func(req uiRequest, source, proof string, code int) uiResponse {
		t.Helper()
		raw, err := json.Marshal(req)
		requireOK(t, err)
		r, err := http.NewRequest("POST", origin+"/api", bytes.NewReader(raw))
		requireOK(t, err)
		r.Header.Set("Origin", source)
		r.Header.Set("Authorization", "Bearer "+proof)
		resp, err := http.DefaultClient.Do(r)
		requireOK(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != code || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: unexpected response %d", req.Action, resp.StatusCode)
		}
		var result uiResponse
		if code == 200 {
			requireOK(t, json.NewDecoder(resp.Body).Decode(&result))
		}
		return result
	}
	load := uiRequest{Action: "load"}
	post(load, "https://example.com", token, 403)
	post(load, origin, "", 403)
	initial := post(load, origin, token, 200)
	if initial.Version != version || initial.Version == "" {
		t.Fatal("missing version")
	}
	cfg := defaults()
	cfg.Pair = post(uiRequest{Action: "newPair"}, origin, token, 200).Data.(string)
	cfg.Host, cfg.Token, cfg.Lanes = "127.0.0.1", "browser-only", 3
	save := uiRequest{Action: "save", Config: cfg}
	saved := post(save, origin, token, 200)
	if saved.Revision == initial.Revision {
		t.Fatal("missing config revision")
	}
	save.Config.Lanes = 8
	post(save, origin, token, 400)
	data := post(load, origin, token, 200).Data.(map[string]any)
	if data["Lanes"] != float64(3) || data["Token"] != cfg.Token || data["Pair"] != cfg.Pair {
		t.Fatal("profile did not round-trip")
	}
}

func TestBrowserTray(t *testing.T) {
	if os.Getenv("PTUN_TRAY_TEST") != "1" {
		t.Skip("needs Windows desktop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	opens := 0
	tray := installTray(func() { opens++ })
	if tray == nil {
		t.Fatal("tray unavailable")
	}
	defer tray.remove()
	hwnd := tray.data.window
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
		t.Fatal("expected a hidden window")
	}
	user32.NewProc("SendMessageW").Call(hwnd, wmTray, 1, wmLeftUp)
	user32.NewProc("SendMessageW").Call(hwnd, tray.restore, 0, 0)
	timer := time.AfterFunc(5*time.Second, tray.exit)
	defer timer.Stop()
	tray.exit()
	tray.run()
	if opens != 2 || tray.installed {
		t.Fatal("tray activation or shutdown failed")
	}
}

// Drive the embedded management page over a real loopback connection using a
// throwaway Chrome profile and DPAPI directory. No default-browser launch.
func TestBrowserRoundTrip(t *testing.T) {
	if os.Getenv("PTUN_BROWSER_TEST") != "1" {
		t.Skip("needs Chrome and tests/ui dependencies")
	}
	a := &application{dir: t.TempDir()}
	defer a.close()
	ui, err := startUI(a)
	requireOK(t, err)
	defer ui.close()
	_, file, _, _ := runtime.Caller(0)
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join(filepath.Dir(file), "..", "tests", "ui", "browser.cjs"))
	cmd.Stdin = strings.NewReader(ui.url)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v %s", err, output)
	}
	c, err := loadSettings(a.dir)
	requireOK(t, err)
	if c.Role != "B" || c.Pair == "" || c.Token != "browser-test" || len(c.Services) != 1 || c.Services[0].Target != 5173 {
		t.Fatal("browser did not persist the expected settings")
	}
}
