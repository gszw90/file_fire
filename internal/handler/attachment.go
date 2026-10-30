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
	writer := &idleWriter{ResponseWriter: c.Writer, rc: http.NewResponseController(c.Writer)}
	user, err := middleware.UserOf(c)
	if err != nil {
		fail(c, err)
		return
	}
	download, err := h.svc.OpenAttachment(c.Request.Context(), user.UserID, req.RoomID, req.AttachmentID, preview)
	if err != nil {
		fail(c, err)
		return
	}
	defer download.Close()
	defer context.AfterFunc(download.Ctx, writer.stop)()
	headers := writer.Header()
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	disposition := "attachment"
	contentType := "application/octet-stream"
	if preview {
		disposition, contentType = "inline", download.MediaType
	}
	contentDisposition := mime.FormatMediaType(disposition, map[string]string{"filename": download.Name})
	if contentDisposition == "" {
		contentDisposition = disposition
	}
	headers.Set("Content-Disposition", contentDisposition)
	headers.Set("Content-Type", contentType)
	http.ServeContent(writer, c.Request, "", download.ModTime, download.File)
}
