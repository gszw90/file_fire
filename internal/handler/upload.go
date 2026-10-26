package handler

import (
	"context"
	"net/http"
	"time"

	"file_fire/internal/dto"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

type UploadHandler struct{ svc *service.UploadService }

func NewUploadHandler(svc *service.UploadService) *UploadHandler { return &UploadHandler{svc: svc} }

func (h *UploadHandler) CreateBatch(c *gin.Context) {
	var req dto.CreateBatchRequest
	if !bindRequest(c, &req, true) {
		return
	}
	b, _, err := h.svc.CreateBatch(c.Request.Context(), middleware.UserOf(c).UserID, req.RoomID, req.BatchRequest)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, b)
}

func (h *UploadHandler) GetBatch(c *gin.Context) {
	var req dto.BatchPath
	if !bindRequest(c, &req, false) {
		return
	}
	b, err := h.svc.GetBatch(c.Request.Context(), middleware.UserOf(c).UserID, req.RoomID, req.BatchID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, b)
}

func (h *UploadHandler) CompleteBatch(c *gin.Context) {
	var req dto.BatchPath
	if !bindRequest(c, &req, false) {
		return
	}
	if err := h.svc.CompleteBatch(c.Request.Context(), middleware.UserOf(c).UserID, req.RoomID, req.BatchID); err != nil {
		fail(c, err)
		return
	}
	ok(c, nil)
}

// PutItem binds only the path: the body is the raw file stream.
func (h *UploadHandler) PutItem(c *gin.Context) {
	var req dto.PutItemRequest
	if !bindRequest(c, &req, false) {
		return
	}
	up, done, err := h.svc.BeginItem(c.Request.Context(), middleware.UserOf(c).UserID, req, c.Request.ContentLength)
	if err == nil && done != nil {
		ok(c, done)
		return
	}
	var item dto.UploadItem
	body := &idleReader{r: c.Request.Body, rc: http.NewResponseController(c.Writer)}
	if err == nil {
		stopWatch := context.AfterFunc(up.Ctx, body.stop)
		item, err = h.svc.ReceiveItem(c.Request.Context(), up, body)
		stopWatch()
	}
	if err != nil {
		// The body may be partly unread; closing avoids draining it before replying.
		c.Header("Connection", "close")
		fail(c, err)
		return
	}
	body.rc.SetReadDeadline(time.Time{})
	ok(c, item)
}
