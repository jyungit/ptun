package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// All window/tray operations run on the WebView2 message thread.
const (
	wmClose      = 0x10
	wmDestroy    = 2
	wmTray       = 0x8000 + 0x51
	wmLeftUp     = 0x202
	wmRightUp    = 0x205
	notifyAdd    = 0
	notifyDelete = 2
)

var (
	shellNotify     = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	controls        = windows.NewLazySystemDLL("comctl32.dll")
	subclass        = controls.NewProc("SetWindowSubclass")
	defaultSubclass = controls.NewProc("DefSubclassProc")
)

type notifyData struct {
	size               uint32
	window             uintptr
	id, flags, message uint32
	icon               uintptr
	tip                [128]uint16
	state, mask        uint32
	info               [256]uint16
	timeout            uint32
	title              [64]uint16
	infoFlags          uint32
	guid               windows.GUID
	balloonIcon        uintptr
}
type tray struct {
	data                    notifyData
	installed, quitting     bool
	taskbarCreated, restore uintptr
}

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func registerMessage(name string) uintptr {
	id, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(utf16(name))))
	return id
}
func restoreExisting() bool {
	hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(utf16("webview"))), uintptr(unsafe.Pointer(utf16("ptun"))))
	if hwnd == 0 {
		return false
	}
	id := registerMessage("ptun.show.window.v2")
	if id == 0 {
		return false
	}
	sent, _, _ := user32.NewProc("PostMessageW").Call(hwnd, id, 0, 0)
	return sent != 0
}

func (t *tray) notify(action uintptr) bool {
	ok, _, _ := shellNotify.Call(action, uintptr(unsafe.Pointer(&t.data)))
	return ok != 0
}
func (t *tray) show() {
	user32.NewProc("ShowWindow").Call(t.data.window, 9) // SW_RESTORE
	user32.NewProc("SetForegroundWindow").Call(t.data.window)
}
func (t *tray) hide() {
	if t.installed {
		user32.NewProc("ShowWindow").Call(t.data.window, 0)
	}
}
func (t *tray) exit() {
	t.quitting = true
	user32.NewProc("PostMessageW").Call(t.data.window, wmClose, 0, 0)
}
func (t *tray) remove() {
	if t.installed {
		t.notify(notifyDelete)
		t.installed = false
	}
}
func (t *tray) menu() {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		t.show()
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	appendItem := user32.NewProc("AppendMenuW")
	appendItem.Call(menu, 0, 1, uintptr(unsafe.Pointer(utf16("打开 ptun"))))
	appendItem.Call(menu, 0x800, 0, 0)
	appendItem.Call(menu, 0, 2, uintptr(unsafe.Pointer(utf16("退出 ptun 并停止隧道"))))
	var point struct{ X, Y int32 }
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	user32.NewProc("SetForegroundWindow").Call(t.data.window)
	cmd, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(point.X), uintptr(point.Y), 0, t.data.window, 0)
	user32.NewProc("PostMessageW").Call(t.data.window, 0, 0, 0)
	switch cmd {
	case 1:
		t.show()
	case 2:
		t.exit()
	}
}
func (t *tray) proc(hwnd, msg, wp, lp, id, ref uintptr) uintptr {
	switch msg {
	case wmTray:
		switch lp {
		case wmLeftUp:
			t.show()
		case wmRightUp:
			t.menu()
		}
		return 0
	case wmClose:
		if t.installed && !t.quitting {
			t.hide()
			return 0
		}
	case wmDestroy:
		t.remove()
	case t.taskbarCreated:
		if msg != 0 && !t.quitting {
			t.installed = t.notify(notifyAdd)
			if !t.installed {
				t.show()
			}
			return 0
		}
	case t.restore:
		if msg != 0 {
			t.show()
			return 0
		}
	}
	ret, _, _ := defaultSubclass.Call(hwnd, msg, wp, lp)
	return ret
}
func installTray(hwnd uintptr) *tray {
	t := &tray{taskbarCreated: registerMessage("TaskbarCreated"), restore: registerMessage("ptun.show.window.v2")}
	var module windows.Handle
	if windows.GetModuleHandleEx(0, nil, &module) != nil {
		return nil
	}
	icon, _, _ := user32.NewProc("LoadImageW").Call(uintptr(module), 2, 1, 0, 0, 0x8040)
	if icon == 0 {
		return nil
	}
	t.data = notifyData{size: uint32(unsafe.Sizeof(t.data)), window: hwnd, id: 1, flags: 7, message: wmTray, icon: icon}
	label, _ := windows.UTF16FromString("ptun v" + version + " · 点对点隧道")
	copy(t.data.tip[:], label)
	ok, _, _ := subclass.Call(hwnd, windows.NewCallback(t.proc), 1, 0)
	if ok == 0 {
		return nil
	}
	t.installed = t.notify(notifyAdd)
	return t
}
