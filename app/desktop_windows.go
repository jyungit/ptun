package main

import (
	"crypto/rand"
	_ "embed"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

//go:embed web/index.html
var uiHTML string

//go:embed web/style.css
var uiCSS string

//go:embed web/app.js
var uiScript string

//go:embed web/network.svg
var networkSVG string

//go:embed web/logo.svg
var logoSVG string

//go:embed VERSION
var versionFile string

var version = strings.TrimSpace(versionFile)

func page(nonce string) string {
	return strings.NewReplacer("__PTUN_VERSION__", version, "/*STYLE*/", uiCSS, "<!--NETWORK-->", networkSVG, "<!--LOGO-->", logoSVG,
		"/*APP*/", strings.ReplaceAll(uiScript, "__PTUN_DOCUMENT__", nonce)).Replace(uiHTML)
}

type application struct {
	lookup  *catalogLookup
	lookups sync.WaitGroup
	dir     string
	current *session
	tray    *tray
}

// RPCs run on WebView2's UI thread. A fresh document capability keeps the
// native API private to our embedded page even if a navigation is attempted.
func (a *application) call(action string, c settings) (any, error) {
	switch action {
	case "load":
		return loadSettings(a.dir)
	case "newPair":
		return newPair(), nil
	case "tray":
		return a.tray != nil && a.tray.installed, nil
	case "hide":
		if a.tray == nil || !a.tray.installed {
			return nil, errors.New("系统托盘不可用，请最小化窗口")
		}
		a.tray.hide()
		return nil, nil
	case "status":
		return a.current.snapshot(), nil
	case "services":
		return nil, a.beginLookup(c)
	case "servicesResult":
		job := a.lookup
		if job == nil {
			return nil, errors.New("服务查询已结束")
		}
		select {
		case <-job.done:
			a.lookup = nil
			return job.list, job.err
		default:
			return nil, nil
		}
	case "cancelServices":
		a.cancelLookup()
		return nil, nil
	case "map":
		if len(c.Mappings) != 1 {
			return nil, errors.New("请选择一个共享服务")
		}
		return a.current.mapService(a.dir, c.Mappings[0])
	case "stop":
		a.current.stop()
		return a.current.snapshot(), nil
	case "save", "start":
		if a.current.snapshot().Running {
			return nil, errors.New("请先停止连接，再修改配置")
		}
		if err := c.check(action == "start"); err != nil {
			return nil, err
		}
		if err := saveSettings(a.dir, c); err != nil {
			return nil, errors.New("无法加密保存配置，请检查当前账户对本地文件夹的写入权限")
		}
		if action == "start" {
			a.current = makeSession()
			a.current.launch(a.dir, c)
		} else {
			a.current = nil
		}
		return c, nil
	default:
		return nil, errors.New("未知操作")
	}
}
func (a *application) close() {
	a.cancelLookup()
	a.lookups.Wait()
	if a.current == nil {
		return
	}
	a.current.stop()
	select {
	case <-a.current.done:
	case <-time.After(6 * time.Second):
	}
}

var user32 = windows.NewLazySystemDLL("user32.dll")

func alert(msg string) {
	text, _ := windows.UTF16PtrFromString(msg)
	title, _ := windows.UTF16PtrFromString("ptun")
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x30)
}
func desktop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	log.SetOutput(io.Discard)
	base := os.Getenv("LOCALAPPDATA")
	dir := filepath.Join(base, "ptun")
	if base == "" || os.MkdirAll(dir, 0700) != nil {
		alert("无法创建本地配置目录。")
		return
	}
	name, _ := windows.UTF16PtrFromString("Local\\ptun-window-" + strings.ToLower(strings.ReplaceAll(dir, "\\", "_")))
	handle, err := windows.CreateMutex(nil, false, name)
	if handle != 0 {
		defer windows.CloseHandle(handle)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if !restoreExisting() {
			alert("ptun 已启动，请从系统托盘或任务栏打开现有窗口。")
		}
		return
	}
	if err != nil {
		alert("无法初始化 ptun 窗口。")
		return
	}
	a := &application{dir: dir}
	defer a.close()
	w := openWindow(a)
	if w == nil {
		alert("无法打开窗口，请检查 Microsoft Edge WebView2 运行时是否已安装。")
		return
	}
	if a.tray != nil {
		defer a.tray.remove()
	}
	w.Run()
}
func openWindow(a *application) webview.WebView {
	metrics := user32.NewProc("GetSystemMetrics")
	width, _, _ := metrics.Call(0)
	height, _, _ := metrics.Call(1)
	dpi, _, _ := user32.NewProc("GetDpiForSystem").Call()
	scale := func(n uint) uint { return n * max(96, uint(dpi)) / 96 }
	w := webview.NewWithOptions(webview.WebViewOptions{
		DataPath: filepath.Join(a.dir, "WebView"), AutoFocus: true,
		WindowOptions: webview.WindowOptions{Title: "ptun", Width: min(scale(1040), uint(width)), Height: min(scale(850), uint(height)-scale(52)), Center: true, IconId: 2},
	})
	if w == nil {
		return nil
	}
	w.SetSize(int(scale(550)), int(scale(480)), webview.HintMin)
	nonce := rand.Text()
	err := w.Bind("ptunCall", func(proof, action string, c settings) (any, error) {
		if proof != nonce {
			return nil, errors.New("无效请求")
		}
		return a.call(action, c)
	})
	if err != nil {
		w.Destroy()
		return nil
	}
	a.tray = installTray(uintptr(w.Window()))
	w.SetHtml(page(nonce))
	return w
}
