package main

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"testing"
	"time"
)

// Opt in on an interactive Windows desktop. Exercise the actual WebView2 RPC
// bridge and Windows profile storage, without the user's clipboard or settings.
func TestNativeWindow(t *testing.T) {
	if os.Getenv("PTUN_WEBVIEW_TEST") != "1" {
		t.Skip("needs WebView2 desktop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	app := &application{dir: t.TempDir()}
	defer app.close()
	w := openWindow(app)
	if w == nil {
		t.Fatal("WebView2 startup failed")
	}
	hwnd := uintptr(w.Window())
	if app.tray == nil || !app.tray.installed {
		t.Fatal("tray unavailable")
	}
	if size := app.tray.data.size; size != 976 {
		t.Fatalf("wrong notify structure %d", size)
	}
	user32.NewProc("SendMessageW").Call(hwnd, wmClose, 0, 0)
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
		t.Fatal("close did not hide window")
	}
	user32.NewProc("SendMessageW").Call(hwnd, wmTray, 1, wmLeftUp)
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible == 0 {
		t.Fatal("tray restore failed")
	}
	app.tray.hide()
	t.Log("tray close and restore passed")
	var result string
	port := freeTCP(t)
	requireOK(t, w.Bind("ptunTestResult", func(value string) {
		if value == "ok" {
			user32.NewProc("SendMessageW").Call(hwnd, wmClose, 0, 0)
			if !app.current.snapshot().Running {
				value = "tray closed running session"
			}
			if c, err := net.DialTimeout("tcp4", loopback(port), time.Second); err != nil {
				value = err.Error()
			} else {
				c.Close()
			}
		}
		result = value
		app.tray.exit()
	}))
	timer := time.AfterFunc(20*time.Second, func() { w.Dispatch(app.tray.exit) })
	defer timer.Stop()
	go func() {
		time.Sleep(1300 * time.Millisecond)
		w.Dispatch(func() {
			w.Eval(fmt.Sprintf(`(async()=>{
 const id=n=>document.getElementById(n), sleep=()=>new Promise(r=>setTimeout(r,80));
 const until=async fn=>{for(let i=0;i<100;i++){if(fn())return true;await sleep()}throw Error('timeout '+id('title').innerText+' '+id('issue').innerText)};
 let result='ok';
 try{
 await until(()=>!id("toggle").disabled);
 id("roleB").click();
 await until(()=>id("Pair").value.length===39);
 id("roleA").click();
 id("openSettings").click();
 id("Host").value="127.0.0.1"; id("Port").value="1"; id("Token").value="desktop-only";
 id('laneChoices').children[2].click();
 id('apply').click();
 await until(()=>!id('settings').open);
 id('add').click();
 id('manual').click();
 id('localPort').value="%d";id('targetPort').value="5173";id('commit').click();
 await until(()=>id('rows').rows.length===1);
 id('toggle').click();
 await until(()=>id("toggle").classList.contains("stop"));
 if(id("Token").type!=="password")throw Error("token visible");
 id('toggle').click();
 await until(()=>!id("toggle").classList.contains("stop"));
 id('toggle').click();
 await until(()=>id("toggle").classList.contains("stop"));
 await sleep();
 }catch(e){result=String(e)}
 window.chrome.webview.postMessage(JSON.stringify({id:9999,method:'ptunTestResult',params:[result]}));
})()`, port))
		})
	}()
	w.Run()
	if result != "ok" {
		t.Fatalf("WebView result %q", result)
	}
	app.close()
	if app.tray.installed || app.current.snapshot().Running {
		t.Fatal("tray exit left an active session")
	}
	l, err := net.Listen("tcp4", loopback(port))
	requireOK(t, err)
	l.Close()
	restored, e := loadSettings(app.dir)
	requireOK(t, e)
	if restored.Lanes != 3 || restored.Role != "A" || restored.Token != "desktop-only" || restored.Pair == "" || len(restored.Mappings) != 1 || restored.Mappings[0].Local != port {
		t.Fatal("WebView settings did not round-trip")
	}
	// Give WebView2 time to close the profile handles before removing the test folder.
	time.Sleep(1200 * time.Millisecond)
}
