package handler

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// StaticHandler serves the built frontend: hashed /assets/* are immutable,
// every other page path falls back to index.html (no-cache). /api and /ws
// never reach here, so their 404s stay API errors.
type StaticHandler struct {
	web   fs.FS
	files http.Handler
}

func NewStaticHandler(web fs.FS) *StaticHandler {
	return &StaticHandler{web: web, files: http.FileServerFS(web)}
}

func (h *StaticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if strings.HasPrefix(p, "api/") || p == "api" || p == "ws" {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(p, "assets/") {
		if _, err := fs.Stat(h.web, p); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		h.files.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, h.web, "index.html")
}
