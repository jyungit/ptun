package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"
)

//go:embed web/app.js web/service-picker.js web/connections.js web/api.js web/speed.js web/firewall.js web/style.css web/logo.svg
var frontend embed.FS

//go:embed web/index.html
var uiHTML string

//go:embed web/network.svg
var networkSVG string

//go:embed web/logo.svg
var logoSVG string

type browserUI struct {
	url    string
	server *http.Server
	cancel context.CancelFunc
}

func startUI(a *application) (*browserUI, error) {
	listener, err := net.Listen("tcp4", loopback(0))
	if err != nil {
		return nil, err
	}
	host, token := listener.Addr().String(), rand.Text()
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{
		Handler:           a.handler(host, token),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	go server.Serve(listener)
	// The fragment is never sent in HTTP URLs. The page removes it on first load.
	return &browserUI{url: "http://" + host + "/#" + token, server: server, cancel: cancel}, nil
}

func (ui *browserUI) close() {
	ui.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if ui.server.Shutdown(ctx) != nil {
		ui.server.Close()
	}
}

type uiRequest struct {
	Action   string
	Config   settings
	Revision uint64
	Port     int
	ID       string
}

type uiResponse struct {
	Data     any
	Revision uint64
	Version  string
	Error    string `json:",omitempty"`
}

func (a *application) execute(req uiRequest) (uiResponse, error) {
	a.mu.Lock()
	if req.Action == "connections" || req.Action == "disconnect" {
		s, rev := a.current, a.revision
		a.mu.Unlock()
		if s == nil || rev != req.Revision {
			return uiResponse{}, errors.New("隧道已更改，请重新打开会话详情。")
		}
		if req.Port < 1 || req.Port > 65535 {
			return uiResponse{}, errors.New("端口无效。")
		}
		result := uiResponse{Revision: rev, Version: version}
		if req.Action == "disconnect" {
			return result, s.disconnect(req.Port, req.ID)
		}
		result.Data = s.connections(req.Port)
		return result, nil
	}
	defer a.mu.Unlock()
	if req.Action == "firewallCheck" || req.Action == "firewallAllow" {
		if req.Revision != a.revision || a.current == nil {
			return uiResponse{}, errors.New("共享已更改，请刷新后重新检查。")
		}
		err := a.current.firewall(req.Action, req.ID)
		return uiResponse{Data: a.current.snapshot().Firewall, Revision: a.revision, Version: version}, err
	}
	mutating := req.Action == "save" || req.Action == "start" || req.Action == "map" || req.Action == "stop"
	if (mutating || req.Action == "speedStart" || req.Action == "speedCancel") && req.Revision != a.revision {
		return uiResponse{}, errors.New("其他页面已更新配置，请刷新后重试。")
	}
	data, err := a.call(req.Action, req.Config)
	if err == nil && mutating {
		a.revision++
	}
	return uiResponse{Data: data, Revision: a.revision, Version: version}, err
}

func (a *application) handler(host, token string) http.Handler {
	page := strings.NewReplacer("__PTUN_VERSION__", version, "__PTUN_OS__", runtime.GOOS, "<!--NETWORK-->", networkSVG, "<!--LOGO-->", logoSVG).Replace(uiHTML)
	root, _ := fs.Sub(frontend, "web")
	assets := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		if r.Host != host {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path != "/api" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if r.URL.Path == "/" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Write([]byte(page))
				return
			}
			assets.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Origin") != "http://"+host || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		var req uiRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return
		}
		var result uiResponse
		var err error
		if req.Action == "services" {
			result.Data, err = a.services(r.Context(), req.Config)
		} else {
			result, err = a.execute(req)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			result = uiResponse{Error: err.Error()}
			w.WriteHeader(http.StatusBadRequest)
		}
		json.NewEncoder(w).Encode(result)
	})
}
