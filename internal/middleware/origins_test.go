package middleware_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"file_fire/internal/config"
	apperr "file_fire/internal/errors"
	"file_fire/internal/testsrv"
	ws "github.com/coder/websocket"
)

func TestMultipleOriginsHTTPAndWebSocket(t *testing.T) {
	extra := []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://192.168.100.141:8080"}
	e := testsrv.Start(t, func(c *config.Config) { c.AllowedOrigins = extra })
	client := e.NewClient()
	u, _ := url.Parse(e.URL)
	for _, origin := range append(extra, e.URL) {
		t.Run(origin, func(t *testing.T) {
			resp := client.Raw("POST", "/api/identity", nil, http.Header{"Origin": {origin}})
			code, _ := testsrv.Decode(resp, nil)
			resp.Body.Close()
			if code != 0 {
				t.Fatalf("identity: %d", code)
			}
			hdr := http.Header{"Origin": {origin}}
			for _, cookie := range client.HTTP.Jar.Cookies(u) {
				hdr.Add("Cookie", cookie.Name+"="+cookie.Value)
			}
			conn, _, err := ws.Dial(t.Context(), "ws"+strings.TrimPrefix(e.URL, "http")+"/ws", &ws.DialOptions{HTTPHeader: hdr})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			if _, _, err := conn.Read(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, origin := range []string{"", "null", "http://localhost:8081", "https://evil.example"} {
		resp := client.Raw("POST", "/api/identity", nil, http.Header{"Origin": {origin}})
		code, _ := testsrv.Decode(resp, nil)
		resp.Body.Close()
		if code != int(apperr.ApiErrCodeInvalidOrigin) {
			t.Errorf("accepted HTTP origin %q: %d", origin, code)
		}
		conn, resp, err := ws.Dial(t.Context(), "ws"+strings.TrimPrefix(e.URL, "http")+"/ws", &ws.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		if conn != nil {
			conn.CloseNow()
		}
		if err == nil || resp == nil || resp.StatusCode == http.StatusSwitchingProtocols {
			t.Errorf("accepted WS origin %q: %v", origin, err)
		}
	}
}
