package desktop

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

//go:embed assets/*
var assets embed.FS

type bridge struct {
	host               string
	run                func(context.Context, []string) ([]byte, error)
	claimed            func()
	mu                 sync.Mutex
	bootstrap, session string
	last               time.Time
	busy               bool
}

func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	if r.Host != b.host || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/", "/app.js", "/dashboard.js", "/profiles.js", "/views.js", "/dialogs.js", "/style.css", "/dashboard.css", "/profiles.css", "/quota.css", "/dialogs.css", "/narrow.css", "/mark.svg", "/antigravity.svg", "/antigravity.png":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		data, err := assets.ReadFile("assets" + path)
		if err != nil {
			w.WriteHeader(404)
			return
		}
		kind := "text/javascript; charset=utf-8"
		switch path {
		case "/index.html":
			kind = "text/html; charset=utf-8"
		case "/style.css", "/dashboard.css", "/profiles.css", "/quota.css", "/dialogs.css", "/narrow.css":
			kind = "text/css; charset=utf-8"
		case "/mark.svg", "/antigravity.svg":
			kind = "image/svg+xml"
		case "/antigravity.png":
			kind = "image/png"
		}
		w.Header().Set("Content-Type", kind)
		w.Write(data)
		return
	case "/session", "/api":
	default:
		w.WriteHeader(404)
		return
	}
	if r.Method != http.MethodPost || r.Header.Get("Origin") != "http://"+b.host || r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	b.mu.Lock()
	login := r.URL.Path == "/session"
	key := b.session
	if login {
		key = b.bootstrap
	}
	if key == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
		b.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	b.last = time.Now()
	if login {
		b.bootstrap = ""
		b.session = rand.Text() + rand.Text()
		token := b.session
		b.mu.Unlock()
		b.claimed()
		// Only the one-time window handoff runs setup. Dashboard refreshes,
		// browser reloads and web actions cannot trigger another install.
		reply := map[string]string{"session": token}
		if notice := startupNotice(r.Context(), b.run); notice != "" {
			reply["shell_notice"] = notice
		}
		json.NewEncoder(w).Encode(reply)
		return
	}
	b.mu.Unlock()
	var a action
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF {
		w.WriteHeader(400)
		return
	}
	if a.Action == "ping" {
		w.Write([]byte("{}"))
		return
	}
	args := a.arguments()
	if args == nil {
		w.WriteHeader(400)
		return
	}
	b.mu.Lock()
	if b.busy {
		b.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		return
	}
	b.busy = true
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.busy = false; b.last = time.Now(); b.mu.Unlock() }()
	result, err := b.run(r.Context(), args)
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	w.Write(result)
}

func (b *bridge) expired(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.busy && now.Sub(b.last) > 3*time.Minute
}
