package app_test

import (
	"context"
	"database/sql"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"file_fire/internal/config"
	"file_fire/internal/gen"
	"file_fire/internal/websocket"
)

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
