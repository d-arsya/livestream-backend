// Command livestream-backend is the small API in front of MediaMTX:
// health, stream status, broadcaster auth, client config, and the
// MediaMTX HTTP auth hook.
package main

import (
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type config struct {
	port           string
	broadcastToken string
	origins        map[string]bool
	publicBaseURL  string
	mediamtxAPI    string
	streamPath     string
	iceServers     []string
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func loadConfig() config {
	c := config{
		port:           env("PORT", "8080"),
		broadcastToken: os.Getenv("BROADCAST_TOKEN"),
		origins:        map[string]bool{},
		publicBaseURL:  strings.TrimRight(env("PUBLIC_BASE_URL", "http://localhost:8889"), "/"),
		mediamtxAPI:    strings.TrimRight(env("MEDIAMTX_API_URL", "http://livestream-mediamtx:9997"), "/"),
		streamPath:     env("STREAM_PATH", "live"),
		iceServers:     splitList(env("ICE_SERVERS", "stun:stun.l.google.com:19302")),
	}
	for _, o := range splitList(env("FRONTEND_ORIGIN", "http://localhost:3000")) {
		c.origins[strings.TrimRight(o, "/")] = true
	}
	return c
}

// cors allows only the configured frontend origins.
func cors(origins map[string]bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Vary", "Origin")
		if o := r.Header.Get("Origin"); origins[o] {
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newMux(c config) http.Handler {
	a := &api{cfg: c, client: &http.Client{Timeout: 3 * time.Second}, presence: newPresence()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", a.health)
	mux.HandleFunc("GET /api/config", a.clientConfig)
	mux.HandleFunc("GET /api/stream/status", a.streamStatus)
	mux.HandleFunc("POST /api/broadcast/auth", a.broadcastAuth)
	mux.HandleFunc("GET /api/broadcast/stats", a.broadcastStats)
	mux.HandleFunc("POST /api/viewer/heartbeat", a.viewerHeartbeat)
	mux.HandleFunc("POST /api/viewer/leave", a.viewerLeave)
	// Called by MediaMTX over the docker network only; Traefik routes just /api and /health.
	mux.HandleFunc("POST /internal/mediamtx/auth", a.mediamtxAuth)
	return cors(c.origins, mux)
}

func main() {
	c := loadConfig()
	if len(c.broadcastToken) < 16 {
		log.Fatal("BROADCAST_TOKEN must be set (at least 16 characters)")
	}
	srv := &http.Server{
		Addr:              ":" + c.port,
		Handler:           newMux(c),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("livestream-backend listening on :%s (path %q, origins %v)", c.port, c.streamPath, splitList(os.Getenv("FRONTEND_ORIGIN")))
	log.Fatal(srv.ListenAndServe())
}
