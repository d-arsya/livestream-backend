package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sync"
	"time"
)

// presence counts viewers in memory only (lost on restart, by design).
// One browser = one viewer, however many tabs it has open: a browser counts while
// at least one of its tabs is visible and heart-beating. A tab that is hidden or
// closed sends "leave"; one that dies silently (mobile kill) expires after presenceTTL.
const (
	presenceTTL      = 15 * time.Second
	presenceMaxBrows = 5000 // cap memory against junk ids
)

var presenceID = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

type presence struct {
	mu   sync.Mutex
	tabs map[string]map[string]time.Time // browser -> tab -> last heartbeat
}

func newPresence() *presence { return &presence{tabs: map[string]map[string]time.Time{}} }

func (p *presence) beat(browser, tab string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.tabs[browser]
	if !ok {
		if len(p.tabs) >= presenceMaxBrows {
			p.pruneLocked(now)
			if len(p.tabs) >= presenceMaxBrows {
				return
			}
		}
		t = map[string]time.Time{}
		p.tabs[browser] = t
	}
	t[tab] = now
}

func (p *presence) leave(browser, tab string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.tabs[browser]; ok {
		delete(t, tab)
		if len(t) == 0 {
			delete(p.tabs, browser)
		}
	}
}

func (p *presence) pruneLocked(now time.Time) {
	for b, t := range p.tabs {
		for tab, seen := range t {
			if now.Sub(seen) > presenceTTL {
				delete(t, tab)
			}
		}
		if len(t) == 0 {
			delete(p.tabs, b)
		}
	}
}

func (p *presence) count(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	return len(p.tabs)
}

// Bodies arrive as text/plain JSON (simple CORS request; sendBeacon on tab close).
func readPresence(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	var body struct {
		Browser string `json:"browser"`
		Tab     string `json:"tab"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&body); err != nil ||
		!presenceID.MatchString(body.Browser) || !presenceID.MatchString(body.Tab) {
		w.WriteHeader(http.StatusBadRequest)
		return "", "", false
	}
	return body.Browser, body.Tab, true
}

func (a *api) viewerHeartbeat(w http.ResponseWriter, r *http.Request) {
	if b, t, ok := readPresence(w, r); ok {
		a.presence.beat(b, t, time.Now())
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *api) viewerLeave(w http.ResponseWriter, r *http.Request) {
	if b, t, ok := readPresence(w, r); ok {
		a.presence.leave(b, t)
		w.WriteHeader(http.StatusNoContent)
	}
}
