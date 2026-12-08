package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type api struct {
	cfg      config
	client   *http.Client
	presence *presence
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *api) tokenOK(t string) bool {
	return t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(a.cfg.broadcastToken)) == 1
}

func (a *api) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type iceServer struct {
	URLs []string `json:"urls"`
}

func (a *api) clientConfig(w http.ResponseWriter, _ *http.Request) {
	ice := []iceServer{}
	if len(a.cfg.iceServers) > 0 {
		ice = append(ice, iceServer{URLs: a.cfg.iceServers})
	}
	base := a.cfg.publicBaseURL + "/" + a.cfg.streamPath
	writeJSON(w, http.StatusOK, map[string]any{
		"whipUrl":    base + "/whip",
		"whepUrl":    base + "/whep",
		"iceServers": ice,
	})
}

// streamStatus is public: viewers never see the audience size.
type streamStatus struct {
	Live  bool       `json:"live"`
	Since *time.Time `json:"since"`
}

type pathInfo struct {
	Available     bool       `json:"available"`
	AvailableTime *time.Time `json:"availableTime"`
	ReaderCount   uint64     `json:"readerCount"`
}

// fetchPath asks the MediaMTX control API about the stream path. The reader count lives
// only in MediaMTX's memory, so no storage is needed. A missing path means "not live".
func (a *api) fetchPath(r *http.Request) (pathInfo, error) {
	var p pathInfo
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet,
		a.cfg.mediamtxAPI+"/v3/paths/get/"+url.PathEscape(a.cfg.streamPath), nil)
	// MediaMTX forwards these credentials to mediamtxAuth with action=api.
	req.SetBasicAuth("backend", a.cfg.broadcastToken)
	res, err := a.client.Do(req)
	if err != nil {
		return p, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return p, json.NewDecoder(res.Body).Decode(&p)
	case http.StatusNotFound:
		return p, nil
	default:
		return p, fmt.Errorf("unexpected status %d", res.StatusCode)
	}
}

func (a *api) streamStatus(w http.ResponseWriter, r *http.Request) {
	p, err := a.fetchPath(r)
	if err != nil {
		log.Printf("mediamtx api: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "media server error"})
		return
	}
	writeJSON(w, http.StatusOK, streamStatus{Live: p.Available, Since: p.AvailableTime})
}

// broadcastStats is for the broadcaster only (Bearer token): live state + viewer count
// (distinct browsers with a visible tab, from in-memory presence).
func (a *api) broadcastStats(w http.ResponseWriter, r *http.Request) {
	if !a.tokenOK(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "token salah"})
		return
	}
	p, err := a.fetchPath(r)
	if err != nil {
		log.Printf("mediamtx api: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "media server error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"live": p.Available, "viewers": a.presence.count(time.Now())})
}

func (a *api) broadcastAuth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid body"})
		return
	}
	if !a.tokenOK(body.Token) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "token salah"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// mediamtxAuth implements MediaMTX authMethod=http: any 2xx allows, anything else denies.
// Reading the stream path is public; publishing needs the broadcaster token
// (WHIP sends it as "Authorization: Bearer", which MediaMTX passes as "token").
func (a *api) mediamtxAuth(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Token    string `json:"token"`
		IP       string `json:"ip"`
		Action   string `json:"action"`
		Path     string `json:"path"`
		Protocol string `json:"protocol"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var allowed bool
	switch req.Action {
	case "read":
		allowed = req.Path == a.cfg.streamPath
	case "publish":
		allowed = req.Path == a.cfg.streamPath && (a.tokenOK(req.Token) || a.tokenOK(req.Password))
	case "api": // our own status calls, sent with Basic auth (see streamStatus)
		allowed = a.tokenOK(req.Password)
	}
	if !allowed {
		log.Printf("mediamtx auth denied: action=%s path=%s protocol=%s ip=%s", req.Action, req.Path, req.Protocol, req.IP)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
}
