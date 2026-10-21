package middleware

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"file_fire/internal/config"
)

// LocalPages keeps this server machine's browser on localhost so aliases use
// its existing host-only identity cookie. Other LAN clients keep their own URL.
func LocalPages(next http.Handler, cfg config.Config) http.Handler {
	scheme := "http"
	if cfg.SecureCookies() {
		scheme = "https"
	}
	local := scheme + "://" + net.JoinHostPort("localhost", strconv.Itoa(cfg.Port))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/r/")
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(peer)
		origin := scheme + "://" + r.Host
		localPeer := err == nil && ip != nil && (ip.IsLoopback() || cfg.AllowsOrigin(scheme+"://"+net.JoinHostPort(ip.String(), strconv.Itoa(cfg.Port))))
		if page && (r.Method == http.MethodGet || r.Method == http.MethodHead) && localPeer && origin != local && cfg.AllowsOrigin(origin) {
			target := *r.URL
			target.Scheme, target.Host = scheme, net.JoinHostPort("localhost", strconv.Itoa(cfg.Port))
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target.String(), http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}
