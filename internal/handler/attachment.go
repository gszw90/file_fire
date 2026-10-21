package handler

import (
	"mime"
	"net/http"
	"sync/atomic"
	"time"

	"file_fire/internal/dto"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

type AttachmentHandler struct{ svc *service.AttachmentService }

func NewAttachmentHandler(svc *service.AttachmentService) *AttachmentHandler {
	return &AttachmentHandler{svc: svc}
}

// idleWriter resets the write deadline before every Write so a stalled
// client cannot pin a download forever; stop aborts it.
type idleWriter struct {
	http.ResponseWriter
	rc      *http.ResponseController
	stopped atomic.Bool
}

func (w *idleWriter) Write(p []byte) (int, error) {
	if w.stopped.Load() {
		return 0, errStopped
	}
	w.rc.SetWriteDeadline(time.Now().Add(streamIdle))
	return w.ResponseWriter.Write(p)
}

func (w *idleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *idleWriter) stop() {
	w.stopped.Store(true)
	w.rc.SetWriteDeadline(time.Now())
}

// Download always serves the file as an attachment.
func (h *AttachmentHandler) Download(c *gin.Context) { h.serve(c, false) }

// Preview serves only server-verified JPEG/PNG/GIF ≤ 20 MB inline.
func (h *AttachmentHandler) Preview(c *gin.Context) { h.serve(c, true) }

// serve streams the file; Range is handled by ServeContent.
func (h *AttachmentHandler) serve(c *gin.Context, preview bool) {
	var req dto.AttachmentPath
	if !bindRequest(c, &req, false) {
		return
	}
	w := &idleWriter{ResponseWriter: c.Writer, rc: http.NewResponseController(c.Writer)}
	d, err := h.svc.OpenAttachment(middleware.UserOf(c).UserID, req.RoomID, req.AttachmentID, preview, w.stop)
	if err != nil {
		fail(c, err)
		return
	}
	defer d.Close()
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	disposition := "attachment"
	ctype := "application/octet-stream"
	if preview {
		disposition, ctype = "inline", d.MediaType
	}
	cd := mime.FormatMediaType(disposition, map[string]string{"filename": d.Name})
	if cd == "" {
		cd = disposition
	}
	hd.Set("Content-Disposition", cd)
	hd.Set("Content-Type", ctype)
	http.ServeContent(w, c.Request, "", d.ModTime, d.File)
}
