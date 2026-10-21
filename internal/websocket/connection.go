package websocket

// connection.go serves page connections: handshake checks, one reader that
// dispatches commands to the Hub, one writer draining the per-connection
// FIFO, and ping keepalive.

import (
	"context"
	"net/http"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/middleware"

	coder "github.com/coder/websocket"
)

const (
	readLimit    = 256 << 10
	pingInterval = 30 * time.Second
	pongTimeout  = 10 * time.Second
	writeTimeout = 10 * time.Second
)

// Handler serves GET /ws. Origin must be in the configured allowlist and
// the identity cookie must be valid; the library's own host check is replaced
// by the shared origin check.
func Handler(h *Hub, identify func(credential string) (dto.User, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !h.Config().AllowsOrigin(r.Header.Get("Origin")) {
			dto.WriteError(w, apperr.Err(apperr.ApiErrCodeInvalidOrigin, "请求来源无效"))
			return
		}
		u, err := identify(middleware.Credential(r))
		if err != nil {
			dto.WriteError(w, err)
			return
		}
		ws, err := coder.Accept(w, r, &coder.AcceptOptions{InsecureSkipVerify: true, CompressionMode: coder.CompressionDisabled})
		if err != nil {
			return
		}
		ws.SetReadLimit(readLimit)
		conn, err := h.Connect(u.UserID)
		if err != nil {
			_ = ws.Close(coder.StatusTryAgainLater, "not ready")
			return
		}
		serve(r.Context(), h, ws, conn)
	})
}

func serve(parent context.Context, h *Hub, ws *coder.Conn, conn *Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		cancel()
		h.Disconnect(conn)
		_ = ws.CloseNow()
	}()
	go func() { // single writer: events leave in queue (commit) order
		defer cancel()
		for {
			select {
			case msg := <-conn.Out():
				wsCtx, wsCancel := context.WithTimeout(ctx, writeTimeout)
				err := ws.Write(wsCtx, coder.MessageText, msg)
				wsCancel()
				if err != nil {
					return
				}
			case <-conn.Done():
				_ = ws.Close(coder.StatusPolicyViolation, "connection closed by server")
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pingCtx, pingCancel := context.WithTimeout(ctx, pongTimeout)
				err := ws.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != coder.MessageText {
			continue
		}
		h.Dispatch(conn, data)
	}
}
