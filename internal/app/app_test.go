package app_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"file_fire/internal/config"
	"file_fire/internal/dto"
	"file_fire/internal/gen"
	"file_fire/internal/testsrv"
	"file_fire/internal/websocket"

	ws "github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestLANPagesKeepRequestedHost(t *testing.T) {
	const origin = "http://192.168.101.103:8080"
	const index = "<!doctype html><title>File Fire</title>"
	cfg := config.Default(t.TempDir())
	cfg.AllowedOrigins = append(cfg.AllowedOrigins, origin)
	web := fstest.MapFS{"index.html": {Data: []byte(index)}}
	a, cleanup, err := gen.NewApp(cfg, websocket.Options{}, web)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)

	for _, tc := range []struct {
		name, path, peer string
	}{
		{"server home", "/", "192.168.101.103:12345"},
		{"server room", "/r/room", "192.168.101.103:12345"},
		{"other device room", "/r/room", "192.168.101.104:12345"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, origin+tc.path, nil)
			req.RemoteAddr = tc.peer
			resp := httptest.NewRecorder()
			a.Handler.ServeHTTP(resp, req)
			if location := resp.Header().Get("Location"); resp.Code != http.StatusOK || location != "" {
				t.Fatalf("got status %d and Location %q, want 200 without a redirect", resp.Code, location)
			}
			if resp.Body.String() != index {
				t.Fatalf("got body %q, want the app page", resp.Body.String())
			}
		})
	}
}

func TestPublicHTTPSBehindProxy(t *testing.T) {
	front := httptest.NewUnstartedServer(nil)
	t.Cleanup(front.Close)
	origin := "https://" + front.Listener.Addr().String()
	cfg, err := config.Parse([]byte("public_url: "+origin), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, cleanup, err := gen.NewApp(cfg, websocket.Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	a.Start()
	local := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/identity", nil)
	local.Header.Set("Origin", "http://localhost:8080")
	localResponse := httptest.NewRecorder()
	a.Handler.ServeHTTP(localResponse, local)
	if cookies := localResponse.Result().Cookies(); localResponse.Code != http.StatusOK || len(cookies) != 1 || cookies[0].Secure {
		t.Fatal("local HTTP identity must still work when the public URL uses HTTPS")
	}
	backend := httptest.NewServer(a.Handler)
	t.Cleanup(backend.Close)
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	front.Config.Handler = httputil.NewSingleHostReverseProxy(target)
	front.StartTLS()
	client := front.Client()
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	post := func(path string, out any) []*http.Cookie {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if code, err := testsrv.Decode(res, out); res.StatusCode != http.StatusOK || code != 0 {
			t.Fatalf("POST %s: status %d, API error %v", path, res.StatusCode, err)
		}
		return res.Cookies()
	}
	if cookies := post("/api/identity", nil); len(cookies) != 1 || !cookies[0].Secure {
		t.Fatal("public HTTPS identity must set a Secure cookie")
	}
	conn, _, err := ws.Dial(ctx, "wss"+strings.TrimPrefix(origin, "https")+"/ws", &ws.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Origin": {origin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var env dto.Envelope
	if err := wsjson.Read(ctx, conn, &env); err != nil || env.Type != "connection.ready" {
		t.Fatalf("connection ready: type %q, error %v", env.Type, err)
	}
	cmd := dto.Envelope{V: 1, Type: "room.create", RequestID: "create", Payload: json.RawMessage(`{}`)}
	if err := wsjson.Write(ctx, conn, cmd); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Read(ctx, conn, &env); err != nil || env.Type != "command.ack" {
		t.Fatalf("create room: type %q, error %v", env.Type, err)
	}
	var room struct {
		ID string `json:"room_id"`
	}
	if err := json.Unmarshal(env.Payload, &room); err != nil || room.ID == "" {
		t.Fatalf("create room payload: %s, error %v", env.Payload, err)
	}
	var invite struct {
		URL string `json:"url"`
	}
	post("/api/room/"+room.ID+"/invite", &invite)
	if prefix := origin + "/r/" + room.ID + "#invite="; !strings.HasPrefix(invite.URL, prefix) || invite.URL == prefix {
		t.Fatalf("wrong public invite URL: %s", invite.URL)
	}
}

func TestRunServesAndDrainsOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cfg := config.Default(t.TempDir())
	cfg.ListenAddr = addr
	a, cleanup, err := gen.NewApp(cfg, websocket.Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		io.WriteString(w, "finished")
	})
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	var resp *http.Response
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err = client.Get("http://" + addr)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(body) != "finished" {
		t.Fatalf("response: %q, %v", body, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop")
	}
	if a.Hub.Ready() {
		t.Fatal("service still ready after shutdown")
	}
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("listener still open")
	}
}

func TestRunStartupErrors(t *testing.T) {
	for _, tls := range []bool{false, true} {
		name := "occupied address"
		if tls {
			name = "invalid TLS files"
		}
		t.Run(name, func(t *testing.T) {
			cfg := config.Default(t.TempDir())
			cfg.ListenAddr = "127.0.0.1:0"
			if tls {
				cfg.TLSCertFile, cfg.TLSKeyFile = "missing-cert.pem", "missing-key.pem"
			} else {
				ln, err := net.Listen("tcp", cfg.ListenAddr)
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
				cfg.ListenAddr = ln.Addr().String()
			}
			a, cleanup, err := gen.NewApp(cfg, websocket.Options{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			if err := a.Run(t.Context()); err == nil {
				t.Fatal("expected startup error")
			}
			if a.Hub.Ready() {
				t.Fatal("service ready after startup failure")
			}
		})
	}
}

func TestConfiguredSweepRoomInterval(t *testing.T) {
	cfg, err := config.Parse([]byte("sweep_room_interval: 5ms"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, cleanup, err := gen.NewApp(cfg, websocket.Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(cfg.DataDir, "store.sqlite")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO bans (id, room_id, user_id, expires_at) VALUES ('ban', 'room', 'user', '2000-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	a.Start()
	deadline := time.Now().Add(time.Second)
	for {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM bans`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("maintenance did not use the configured interval")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
