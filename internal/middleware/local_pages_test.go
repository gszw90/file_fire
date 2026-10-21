package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"file_fire/internal/config"
	"file_fire/internal/middleware"
)

func TestLocalBrowserUsesOneCookieHost(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.AllowedOrigins = append(cfg.AllowedOrigins, "http://192.168.100.141:8080")
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := middleware.LocalPages(next, cfg)
	for _, tc := range []struct {
		name, host, peer, path string
		redirect               bool
	}{
		{"loopback alias", "127.0.0.1:8080", "127.0.0.1:12345", "/", true},
		{"local LAN alias", "192.168.100.141:8080", "192.168.100.141:12345", "/r/room?source=link", true},
		{"localhost stable", "localhost:8080", "127.0.0.1:12345", "/", false},
		{"other computer", "192.168.100.141:8080", "192.168.100.142:12345", "/r/room", false},
		{"untrusted host", "evil.example:8080", "127.0.0.1:12345", "/", false},
		{"API stable", "127.0.0.1:8080", "127.0.0.1:12345", "/api/room", false},
		{"assets stable", "127.0.0.1:8080", "127.0.0.1:12345", "/assets/app.js", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if tc.redirect {
				if rec.Code != http.StatusFound || rec.Header().Get("Location") != "http://localhost:8080"+tc.path || rec.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("redirect: %d %v", rec.Code, rec.Header())
				}
			} else if rec.Code != http.StatusOK {
				t.Fatalf("unexpected redirect: %d", rec.Code)
			}
		})
	}
}
