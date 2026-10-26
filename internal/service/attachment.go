package service

import (
	"context"
	"os"
	"time"

	apperr "file_fire/internal/errors"
	"file_fire/internal/repo"
	"file_fire/internal/storage"
	"file_fire/internal/websocket"
)

type AttachmentService struct {
	hub         *websocket.Hub
	attachments *repo.AttachmentRepo
	files       *storage.Files
}

func NewAttachmentService(hub *websocket.Hub, attachments *repo.AttachmentRepo, files *storage.Files) *AttachmentService {
	return &AttachmentService{hub: hub, attachments: attachments, files: files}
}

// Download is an authorised open attachment. Close must be called. Ctx is
// done when leave, kick or destroy stops the download; the caller must then
// abort the response write.
type Download struct {
	Ctx       context.Context
	File      *os.File
	Name      string
	MediaType string
	ModTime   time.Time
	Close     func()
}

// OpenAttachment authorises a download/preview and registers it so leave,
// kick and destroy can stop it.
func (s *AttachmentService) OpenAttachment(ctx context.Context, userID, roomID, attID string, preview bool) (*Download, error) {
	var d *Download
	err := s.hub.WithMember(ctx, roomID, userID, func(rt *websocket.Room) error {
		a, err := s.attachments.Get(ctx, roomID, attID)
		if err != nil {
			return err
		}
		if a == nil || (preview && !a.Previewable) {
			return apperr.Err(apperr.ApiErrCodeNotFound, "附件不存在")
		}
		f, err := s.files.OpenAttachment(roomID, attID)
		if err != nil {
			return apperr.Err(apperr.ApiErrCodeStorageUnavailable, "附件暂时不可读")
		}
		ctx, remove := rt.AddTransfer(userID)
		context.AfterFunc(ctx, func() { f.Close() })
		d = &Download{Ctx: ctx, File: f, Name: a.OriginalName, MediaType: a.MediaType, ModTime: a.CreatedAt, Close: func() {
			remove()
			f.Close()
		}}
		return nil
	})
	return d, err
}
