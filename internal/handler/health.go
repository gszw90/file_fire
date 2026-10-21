package handler

import (
	apperr "file_fire/internal/errors"
	"file_fire/internal/websocket"

	"github.com/gin-gonic/gin"
)

type HealthHandler struct{ hub *websocket.Hub }

func NewHealthHandler(hub *websocket.Hub) *HealthHandler { return &HealthHandler{hub: hub} }

func (h *HealthHandler) Check(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !h.hub.Ready() {
		fail(c, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "服务未就绪"))
		return
	}
	ok(c, gin.H{"status": "ok"})
}
