package main

import (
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

	"golang.org/x/sys/windows"
)

//go:embed VERSION
var versionFile string

var version = strings.TrimSpace(versionFile)

// HTTP handlers serialize access to the active session and profile. A revision
// prevents another browser tab from silently replacing newer settings.
type application struct {
	mu       sync.Mutex
	revision uint64
	dir      string
	current  *session
}

// Caller holds mu. Slow catalog requests run separately with their own context.
func (a *application) call(action string, c settings) (any, error) {
	switch action {
	case "load":
		return loadSettings(a.dir)
	case "newPair":
		return newPair(), nil
	case "status":
		return a.current.snapshot(), nil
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
	a.mu.Lock()
	defer a.mu.Unlock()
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
			alert("ptun 已启动，请从系统托盘打开管理页。")
		}
		return
	}
	if err != nil {
		alert("无法初始化 ptun。")
		return
	}
	a := &application{dir: dir}
	defer a.close()
	ui, err := startUI(a)
	if err != nil {
		alert("无法启动本机管理服务。")
		return
	}
	defer ui.close()
	t := installTray(func() {
		if err := windows.ShellExecute(0, utf16("open"), utf16(ui.url), nil, nil, windows.SW_SHOWNORMAL); err != nil {
			alert("无法打开管理页。请设置默认浏览器后，单击托盘图标重试。")
		}
	})
	if t == nil {
		alert("无法创建系统托盘图标，ptun 已退出。")
		return
	}
	defer t.remove()
	t.show()
	t.run()
}
