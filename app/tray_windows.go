package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// All window/tray operations run on the locked desktop thread.
const (
	wmClose      = 0x10
	wmDestroy    = 2
	wmTray       = 0x8000 + 0x51
	wmLeftUp     = 0x202
	wmRightUp    = 0x205
	notifyAdd    = 0
	notifyDelete = 2
)

var shellNotify = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")

const trayClass = "ptun.tray"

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
	installed               bool
	show                    func()
	taskbarCreated, restore uintptr
}

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func registerMessage(name string) uintptr {
	id, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(utf16(name))))
	return id
}
func restoreExisting() bool {
	hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(utf16(trayClass))), uintptr(unsafe.Pointer(utf16("ptun"))))
	if hwnd == 0 {
		return false
	}
	id := registerMessage("ptun.open.browser")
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
func (t *tray) exit() {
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
	appendItem.Call(menu, 0, 1, uintptr(unsafe.Pointer(utf16("打开管理页"))))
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
func (t *tray) proc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmTray:
		switch lp {
		case wmLeftUp:
			t.show()
		case wmRightUp:
			t.menu()
		}
		return 0
	case wmDestroy:
		t.remove()
		user32.NewProc("PostQuitMessage").Call(0)
		return 0
	case t.taskbarCreated:
		if msg != 0 {
			t.installed = t.notify(notifyAdd)
			if !t.installed {
				alert("无法恢复托盘图标，ptun 将退出。")
				t.exit()
			}
			return 0
		}
	case t.restore:
		if msg != 0 {
			t.show()
			return 0
		}
	}
	ret, _, _ := user32.NewProc("DefWindowProcW").Call(hwnd, msg, wp, lp)
	return ret
}

// A hidden top-level window receives shell broadcasts (including Explorer
// restarts), tray callbacks and the second-instance activation message.
type windowClass struct {
	style                    uint32
	proc                     uintptr
	classExtra, windowExtra  int32
	instance                 windows.Handle
	icon, cursor, background uintptr
	menu, name               *uint16
}

func installTray(show func()) *tray {
	t := &tray{show: show, taskbarCreated: registerMessage("TaskbarCreated"), restore: registerMessage("ptun.open.browser")}
	var module windows.Handle
	if windows.GetModuleHandleEx(0, nil, &module) != nil {
		return nil
	}
	icon, _, _ := user32.NewProc("LoadImageW").Call(uintptr(module), 2, 1, 0, 0, 0x8040)
	if icon == 0 {
		icon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512) // IDI_APPLICATION in development builds
	}
	class := windowClass{proc: windows.NewCallback(t.proc), instance: module, name: utf16(trayClass)}
	atom, _, _ := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return nil
	}
	hwnd, _, _ := user32.NewProc("CreateWindowExW").Call(0, atom, uintptr(unsafe.Pointer(utf16("ptun"))), 0, 0, 0, 0, 0, 0, 0, uintptr(module), 0)
	if hwnd == 0 {
		return nil
	}
	t.data = notifyData{size: uint32(unsafe.Sizeof(t.data)), window: hwnd, id: 1, flags: 7, message: wmTray, icon: icon}
	label, _ := windows.UTF16FromString("ptun v" + version + " · 点对点隧道")
	copy(t.data.tip[:], label)
	t.installed = t.notify(notifyAdd)
	if !t.installed {
		user32.NewProc("DestroyWindow").Call(hwnd)
		return nil
	}
	return t
}

func (t *tray) run() {
	var msg struct {
		hwnd    uintptr
		message uint32
		wp, lp  uintptr
		time    uint32
		x, y    int32
		private uint32
	}
	get, dispatch := user32.NewProc("GetMessageW"), user32.NewProc("DispatchMessageW")
	for {
		ok, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ok) <= 0 {
			return
		}
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
