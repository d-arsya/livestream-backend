package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testToken = "0123456789abcdef0123456789abcdef"

func testServer(t *testing.T, mediamtx http.HandlerFunc) http.Handler {
	t.Helper()
	c := config{
		broadcastToken: testToken,
		origins:        map[string]bool{"https://pantau.example.com": true},
		publicBaseURL:  "https://live-api.example.com",
		streamPath:     "live",
		iceServers:     []string{"stun:stun.l.google.com:19302"},
	}
	if mediamtx != nil {
		m := httptest.NewServer(mediamtx)
		t.Cleanup(m.Close)
		c.mediamtxAPI = m.URL
	}
	return newMux(c)
}

func do(h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMediamtxAuth(t *testing.T) {
	h := testServer(t, nil)
	cases := []struct {
		name string
		body string
		want int
	}{
		{"read live is public", `{"action":"read","path":"live","protocol":"webrtc"}`, 200},
		{"publish with bearer token", `{"action":"publish","path":"live","token":"` + testToken + `"}`, 200},
		{"publish with password", `{"action":"publish","path":"live","password":"` + testToken + `"}`, 200},
		{"publish without token", `{"action":"publish","path":"live"}`, 401},
		{"publish wrong token", `{"action":"publish","path":"live","token":"nope"}`, 401},
		{"publish other path", `{"action":"publish","path":"other","token":"` + testToken + `"}`, 401},
		{"read other path", `{"action":"read","path":"other"}`, 401},
		{"playback denied", `{"action":"playback","path":"live","token":"` + testToken + `"}`, 401},
		{"api without credentials denied", `{"action":"api","path":""}`, 401},
		{"api with token as password", `{"action":"api","user":"backend","password":"` + testToken + `"}`, 200},
		{"metrics denied", `{"action":"metrics","password":"` + testToken + `"}`, 401},
		{"garbage", `not json`, 400},
	}
	for _, tc := range cases {
		if got := do(h, "POST", "/internal/mediamtx/auth", tc.body, nil).Code; got != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, got, tc.want)
		}
	}
}

func TestBroadcastAuth(t *testing.T) {
	h := testServer(t, nil)
	if got := do(h, "POST", "/api/broadcast/auth", `{"token":"`+testToken+`"}`, nil).Code; got != 200 {
		t.Errorf("valid token: got %d", got)
	}
	if got := do(h, "POST", "/api/broadcast/auth", `{"token":"wrong"}`, nil).Code; got != 401 {
		t.Errorf("wrong token: got %d", got)
	}
	if got := do(h, "POST", "/api/broadcast/auth", `{"token":""}`, nil).Code; got != 401 {
		t.Errorf("empty token: got %d", got)
	}
	if got := do(h, "GET", "/api/broadcast/auth", "", nil).Code; got != 405 {
		t.Errorf("GET: got %d", got)
	}
}

func TestCORS(t *testing.T) {
	h := testServer(t, nil)
	rec := do(h, "GET", "/health", "", map[string]string{"Origin": "https://pantau.example.com"})
	if rec.Code != 200 || rec.Header().Get("Access-Control-Allow-Origin") != "https://pantau.example.com" {
		t.Errorf("allowed origin: code %d acao %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	rec = do(h, "GET", "/health", "", map[string]string{"Origin": "https://evil.example.com"})
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("foreign origin got ACAO %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	rec = do(h, "OPTIONS", "/api/broadcast/auth", "", map[string]string{"Origin": "https://pantau.example.com"})
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Headers") != "Authorization, Content-Type" {
		t.Errorf("preflight: code %d headers %v", rec.Code, rec.Header())
	}
}

func TestStreamStatus(t *testing.T) {
	cases := []struct {
		name     string
		mtx      http.HandlerFunc
		wantCode int
		want     streamStatus
	}{
		{"live", func(w http.ResponseWriter, r *http.Request) {
			if _, pass, _ := r.BasicAuth(); pass != testToken || r.URL.Path != "/v3/paths/get/live" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(`{"name":"live","available":true,"availableTime":"2026-12-08T10:00:00Z","readerCount":3}`))
		}, 200, streamStatus{Live: true}},
		{"no publisher", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"path not found"}`))
		}, 200, streamStatus{}},
		{"mediamtx error", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }, 502, streamStatus{}},
	}
	for _, tc := range cases {
		rec := do(testServer(t, tc.mtx), "GET", "/api/stream/status", "", nil)
		if rec.Code != tc.wantCode {
			t.Errorf("%s: code %d want %d", tc.name, rec.Code, tc.wantCode)
			continue
		}
		if tc.wantCode != 200 {
			continue
		}
		var got streamStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got.Live != tc.want.Live || strings.Contains(rec.Body.String(), "viewers") {
			t.Errorf("%s: got %+v want %+v", tc.name, got, tc.want)
		}
	}
}

func TestClientConfig(t *testing.T) {
	rec := do(testServer(t, nil), "GET", "/api/config", "", nil)
	var got struct {
		WhipURL, WhepURL string
		IceServers       []iceServer
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.WhipURL != "https://live-api.example.com/live/whip" || got.WhepURL != "https://live-api.example.com/live/whep" || len(got.IceServers) != 1 {
		t.Errorf("config: %+v", got)
	}
}

func TestBroadcastStats(t *testing.T) {
	h := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"available":true,"readerCount":4}`))
	})
	if got := do(h, "GET", "/api/broadcast/stats", "", nil).Code; got != 401 {
		t.Errorf("no token: got %d", got)
	}
	if got := do(h, "GET", "/api/broadcast/stats", "", map[string]string{"Authorization": "Bearer wrong"}).Code; got != 401 {
		t.Errorf("wrong token: got %d", got)
	}
	for _, tab := range []string{"tab-aaaa1", "tab-bbbb2"} { // same browser, two tabs = one viewer
		do(h, "POST", "/api/viewer/heartbeat", `{"browser":"browser-1","tab":"`+tab+`"}`, nil)
	}
	do(h, "POST", "/api/viewer/heartbeat", `{"browser":"browser-2","tab":"tab-cccc3"}`, nil)
	rec := do(h, "GET", "/api/broadcast/stats", "", map[string]string{"Authorization": "Bearer " + testToken})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"live":true,"viewers":2}` {
		t.Errorf("stats: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPresence(t *testing.T) {
	p := newPresence()
	now := time.Now()
	p.beat("browser-1", "tab-1", now)
	p.beat("browser-1", "tab-2", now)
	p.beat("browser-2", "tab-3", now)
	if n := p.count(now); n != 2 {
		t.Fatalf("2 browsers, 3 tabs: got %d", n)
	}
	p.leave("browser-1", "tab-1") // other tab still visible
	if n := p.count(now); n != 2 {
		t.Fatalf("one tab left: got %d", n)
	}
	p.leave("browser-1", "tab-2")
	if n := p.count(now); n != 1 {
		t.Fatalf("all tabs left: got %d", n)
	}
	if n := p.count(now.Add(presenceTTL + time.Second)); n != 0 {
		t.Fatalf("expired: got %d", n)
	}
}

func TestPresenceEndpoints(t *testing.T) {
	h := testServer(t, nil)
	if got := do(h, "POST", "/api/viewer/heartbeat", `{"browser":"x","tab":"tab-1234"}`, nil).Code; got != 400 {
		t.Errorf("short id: got %d", got)
	}
	if got := do(h, "POST", "/api/viewer/heartbeat", `{"browser":"bad id with spaces","tab":"tab-1234"}`, nil).Code; got != 400 {
		t.Errorf("bad id: got %d", got)
	}
	if got := do(h, "POST", "/api/viewer/heartbeat", `{"browser":"browser-1","tab":"tab-1234"}`, nil).Code; got != 204 {
		t.Errorf("heartbeat: got %d", got)
	}
	if got := do(h, "POST", "/api/viewer/leave", `{"browser":"browser-1","tab":"tab-1234"}`, nil).Code; got != 204 {
		t.Errorf("leave: got %d", got)
	}
}
