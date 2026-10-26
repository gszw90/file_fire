package handler

import (
	"context"
	"mime"
	"net/http"

	"file_fire/internal/dto"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

type AttachmentHandler struct{ svc *service.AttachmentService }

func NewAttachmentHandler(svc *service.AttachmentService) *AttachmentHandler {
	return &AttachmentHandler{svc: svc}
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
	d, err := h.svc.OpenAttachment(c.Request.Context(), middleware.UserOf(c).UserID, req.RoomID, req.AttachmentID, preview)
	if err != nil {
		fail(c, err)
		return
	}
	defer d.Close()
	defer context.AfterFunc(d.Ctx, w.stop)()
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
