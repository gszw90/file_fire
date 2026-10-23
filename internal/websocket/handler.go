package websocket

// handler.go moves frames between a page and the Hub. Only one goroutine
// writes, so events reach the page in the order their changes committed.

import (
	"context"
	"time"

	"file_fire/internal/middleware"

	ws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

const (
	readLimit    = 256 << 10
	pingInterval = 30 * time.Second
	pongTimeout  = 10 * time.Second
	writeTimeout = 10 * time.Second
)

// Handler serves GET /ws behind NoStore, RequireOrigin and RequireUser, so a
// refused handshake answers like any API error.
func Handler(h *Hub) gin.HandlerFunc {
	return func(c *gin.Context) {
		wsConn, err := ws.Accept(c.Writer, c.Request, &ws.AcceptOptions{InsecureSkipVerify: true, CompressionMode: ws.CompressionDisabled})
		if err != nil {
			return
		}
		wsConn.SetReadLimit(readLimit)
		conn, err := h.Connect(middleware.UserOf(c).UserID)
		if err != nil {
			_ = wsConn.Close(ws.StatusTryAgainLater, "not ready")
			return
		}
		serve(c.Request.Context(), h, wsConn, conn)
	}
}

func serve(parent context.Context, h *Hub, wsConn *ws.Conn, conn *Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		cancel()
		h.Disconnect(conn)
		_ = wsConn.CloseNow()
	}()
	go func() { // single writer: events leave in queue (commit) order
		defer cancel()
		for {
			select {
			case msg := <-conn.Out():
				wsCtx, wsCancel := context.WithTimeout(ctx, writeTimeout)
				err := wsConn.Write(wsCtx, ws.MessageText, msg)
				wsCancel()
				if err != nil {
					return
				}
			case <-conn.Done():
				_ = wsConn.Close(ws.StatusPolicyViolation, "connection closed by server")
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
				err := wsConn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		typ, data, err := wsConn.Read(ctx)
		if err != nil {
			return
		}
		if typ != ws.MessageText {
			continue
		}
		h.Dispatch(conn, data)
	}
}
