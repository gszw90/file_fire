package handler

import (
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"file_fire/internal/dto"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

// streamIdle is the per-read/write idle deadline for file streams; there is
// no short total transfer timeout.
const streamIdle = 60 * time.Second

var errStopped = errors.New("transfer cancelled")

type UploadHandler struct{ svc *service.UploadService }

func NewUploadHandler(svc *service.UploadService) *UploadHandler { return &UploadHandler{svc: svc} }

// idleReader resets the read deadline before every Read; stop makes the
// pending and all later reads fail at once.
type idleReader struct {
	r       io.Reader
	rc      *http.ResponseController
	stopped atomic.Bool
}

func (b *idleReader) Read(p []byte) (int, error) {
	if b.stopped.Load() {
		return 0, errStopped
	}
	b.rc.SetReadDeadline(time.Now().Add(streamIdle))
	return b.r.Read(p)
}

func (b *idleReader) stop() {
	b.stopped.Store(true)
	b.rc.SetReadDeadline(time.Now())
}

func (h *UploadHandler) CreateBatch(c *gin.Context) {
	var req dto.CreateBatchRequest
	if !bindRequest(c, &req, true) {
		return
	}
	b, _, err := h.svc.CreateBatch(middleware.UserOf(c).UserID, req.RoomID, req.BatchRequest)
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
	b, err := h.svc.GetBatch(middleware.UserOf(c).UserID, req.RoomID, req.BatchID)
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
	if err := h.svc.CompleteBatch(middleware.UserOf(c).UserID, req.RoomID, req.BatchID); err != nil {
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
	body := &idleReader{r: c.Request.Body, rc: http.NewResponseController(c.Writer)}
	item, err := h.svc.PutItem(middleware.UserOf(c).UserID, req.RoomID, req.BatchID, req.UploadID, body, c.Request.ContentLength, body.stop)
	if err != nil {
		// The body may be partly unread; closing avoids draining it before replying.
		c.Header("Connection", "close")
		fail(c, err)
		return
	}
	body.rc.SetReadDeadline(time.Time{})
	ok(c, item)
}
