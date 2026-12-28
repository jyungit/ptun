package main

import (
	_ "embed"
	"errors"
	"strings"
	"sync"
	"time"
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
	case "speedStart", "speedCancel":
		return nil, a.current.controlSpeed(action == "speedStart", c.Lanes)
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
