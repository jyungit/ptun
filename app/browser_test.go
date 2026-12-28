package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBrowserManagement(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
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
