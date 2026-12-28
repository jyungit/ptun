package main

import (
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
