package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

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
